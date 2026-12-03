package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/iandeherdt/Maestro/internal/conventions"
	"github.com/iandeherdt/Maestro/internal/itch"
)

const itchUsage = `usage:
  maestro itch                       what is set up for itch.io: the page, the key, the
                                     repository's secrets (in a checkout of the game)
  maestro itch set USER/GAME         name the game's page in conventions/itch/settings.sh,
        [--channel NAME]             adding the itch pack first when the checkout lacks it
  maestro itch key                   store an itch.io API key on this machine, check it, and
                                     offer it to GitHub as the repository secret BUTLER_API_KEY
  maestro itch test                  check everything an upload needs, without uploading;
                                     exits 1 when something is missing
  maestro itch test --upload         then build the game for the browser here and upload it
        [--target USER/GAME]         (needs Unity with Web Build Support); --target and
        [--channel NAME]             --channel send this one upload elsewhere, such as a test page
  maestro itch release [VERSION]     release the game: CI builds main and uploads it to the
        [--ref BRANCH]               page, shown as VERSION (needs the gh command). Merges to
                                     main are not uploaded otherwise; a ticket can ask for a
                                     release too, its pull request sets ITCH_RELEASE
  maestro itch remove                delete the stored key

All of them take --to DIR, the checkout of the game (default: the current
folder). The key is kept in the setup folder, readable by you only, and is
never given to the agent or to the sandbox. CI uploads with its own copy, the
repository secret BUTLER_API_KEY. Make a key at
https://itch.io/user/settings/api-keys.`

// itchBase is itch.io's API; tests point it elsewhere.
var itchBase = itch.DefaultBase

// ghCommand runs the gh command with the given input; tests replace it.
var ghCommand = func(stdin string, args ...string) (string, error) {
	if _, err := exec.LookPath("gh"); err != nil {
		return "", errNoGH
	}
	cmd := exec.Command("gh", args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

var errNoGH = errors.New("the gh command is not installed")

func itchKeyFile(dir string) string { return filepath.Join(dir, "itch-api-key") }

func readItchKey(dir string) (string, error) {
	raw, err := os.ReadFile(itchKeyFile(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(raw)), err
}

func writeItchKey(dir, key string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := itchKeyFile(dir) + ".tmp"
	if err := os.WriteFile(tmp, []byte(key+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, itchKeyFile(dir))
}

// itchCmd is what one run of `maestro itch` works with.
type itchCmd struct {
	setupDir string // where the key is kept
	dir      string // the game's checkout
	stdin    io.Reader
	in       *bufio.Reader
	out, err io.Writer
}

// runItch is `maestro itch`.
func runItch(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("itch", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", "", "where setup keeps its state")
	to := fl.String("to", ".", "the checkout of the game")
	channel := fl.String("channel", "", "the channel")
	target := fl.String("target", "", "the page, for one upload")
	upload := fl.Bool("upload", false, "build and upload")
	ref := fl.String("ref", "main", "the branch to release")
	var words []string
	for {
		if err := fl.Parse(args); err != nil {
			fmt.Fprintln(stderr, itchUsage)
			return 2
		}
		if fl.NArg() == 0 {
			break
		}
		words = append(words, fl.Arg(0))
		args = fl.Args()[1:]
	}
	c := &itchCmd{stdin: stdin, in: bufio.NewReader(stdin), out: stdout, err: stderr}
	var err error
	if c.dir, err = filepath.Abs(*to); err != nil {
		return report(stderr, err)
	}
	c.setupDir = *dir
	if c.setupDir == "" {
		if c.setupDir, err = configDir(); err != nil {
			return report(stderr, explain("no configuration directory was found for this user, pass --dir: %v", err))
		}
	}
	if c.setupDir, err = filepath.Abs(c.setupDir); err != nil {
		return report(stderr, err)
	}
	ctx, stop := interruptible()
	defer stop()
	verb := ""
	if len(words) > 0 {
		verb = words[0]
	}
	switch {
	case verb == "" || verb == "status" && len(words) == 1:
		c.report(ctx, false)
		return 0
	case verb == "test" && len(words) == 1:
		if c.report(ctx, *upload) > 0 {
			return 1
		}
		if !*upload {
			fmt.Fprintln(stdout, "\nReady. To build and upload from this machine too: maestro itch test --upload")
			return 0
		}
		return c.upload(ctx, *target, *channel)
	case verb == "release" && len(words) <= 2:
		version := ""
		if len(words) == 2 {
			version = words[1]
		}
		return c.release(version, *ref)
	case verb == "set" && len(words) == 2:
		return c.set(ctx, words[1], *channel)
	case verb == "key" && len(words) == 1:
		return c.key(ctx)
	case verb == "remove" && len(words) == 1:
		if err := os.Remove(itchKeyFile(c.setupDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return report(stderr, err)
		}
		fmt.Fprintln(stdout, "The itch.io API key is removed from this machine. Revoke it at https://itch.io/user/settings/api-keys too;")
		fmt.Fprintln(stdout, "the repository secret BUTLER_API_KEY is a copy and stays until you delete it on GitHub.")
		return 0
	}
	fmt.Fprintln(stderr, itchUsage)
	return 2
}

// repo is the GitHub repository of the checkout, empty when it has none.
func (c *itchCmd) repo() string {
	out, err := exec.Command("git", "-C", c.dir, "config", "--get", "remote.origin.url").Output()
	if err != nil {
		return ""
	}
	if m := remoteRE.FindStringSubmatch(strings.TrimSpace(string(out))); m != nil {
		return m[1] + "/" + m[2]
	}
	return ""
}

// secrets are the names of the repository's Actions secrets.
func (c *itchCmd) secrets(repo string) ([]string, error) {
	out, err := ghCommand("", "secret", "list", "--repo", repo, "--app", "actions", "--json", "name", "--jq", ".[].name")
	if err != nil {
		if errors.Is(err, errNoGH) {
			return nil, err
		}
		return nil, fmt.Errorf("gh secret list: %s", plain(out, 200))
	}
	return strings.Fields(out), nil
}

func (c *itchCmd) client(key string) *itch.Client { return &itch.Client{Base: itchBase, Key: key} }

// report prints what an upload needs, line by line, and returns how many
// things are missing. local is true when the upload is from this machine,
// which needs the key here but not the repository's secrets.
func (c *itchCmd) report(ctx context.Context, local bool) int {
	missing := 0
	line := func(ok bool, format string, a ...any) {
		mark := "ok  "
		if !ok {
			mark = "todo"
			missing++
		}
		fmt.Fprintf(c.out, "  %s  %s\n", mark, fmt.Sprintf(format, a...))
	}
	note := func(format string, a ...any) { fmt.Fprintf(c.out, "        %s\n", fmt.Sprintf(format, a...)) }
	fmt.Fprintf(c.out, "itch.io for %s\n", c.dir)

	// The pack and its settings.
	settings, err := itch.ReadSettings(c.dir)
	if err != nil {
		line(false, "the itch pack is not in this checkout")
		note("in a checkout of the Unity game: maestro itch set USER/GAME (it adds the pack)")
		return missing
	}
	if out, err := exec.Command("sh", filepath.Join(c.dir, "conventions/itch/verify.sh")).CombinedOutput(); err != nil {
		line(false, "the settings do not pass their check:")
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			note("%s", l)
		}
		return missing
	}
	if settings.Target == "" {
		line(false, "no page is named, so nothing is uploaded")
		note("maestro itch set USER/GAME, from the page's address https://USER.itch.io/GAME")
	} else {
		line(true, "the page: %s, channel %s", settings.Target, settings.Channel)
	}

	// The key, and the page as itch.io sees it.
	key, err := readItchKey(c.setupDir)
	if err == nil && key == "" {
		key = strings.TrimSpace(os.Getenv("BUTLER_API_KEY"))
	}
	if key == "" {
		if local {
			line(false, "no itch.io API key on this machine")
		} else {
			fmt.Fprintln(c.out, "  --    no itch.io API key on this machine, so the page is not checked (CI uses its own secret)")
		}
		note("maestro itch key")
	} else {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cl := c.client(key)
		user, cred, err := cl.Who(cctx)
		if err != nil {
			line(false, "itch.io does not accept the stored key: %v", err)
			note("store a new one: maestro itch key")
		} else {
			line(true, "the API key %s on itch.io", plain(itch.Describe(user, cred), 200))
			if user == "" {
				user = "the key"
			}
			if settings.Target != "" {
				games, err := cl.Games(cctx)
				g, found := itch.Find(games, settings.Target)
				switch {
				case itch.IsScope(err):
					fmt.Fprintf(c.out, "  --    the key may not list your pages (it lacks the scope profile:games), so %s is not checked here\n", settings.Target)
					note("butler checks it on the first upload; a key from https://itch.io/user/settings/api-keys without limits checks it here too")
				case err != nil:
					line(false, "the pages of %s cannot be listed: %v", plain(user, 60), err)
				case !found:
					line(false, "%s is not a page that %s can upload to", settings.Target, plain(user, 60))
					note("make it on itch.io (Dashboard, Create new project, Kind of project: HTML), or fix the name: maestro itch set USER/GAME")
				default:
					state := "a draft"
					if g.Published {
						state = "published"
					}
					line(true, "%s is %q, %s", settings.Target, plain(g.Title, 60), state)
					if g.Type != "html" {
						line(false, "its Kind of project is %q, not HTML, so it will not play in the browser", plain(g.Type, 20))
						note("on itch.io: Edit game, Kind of project: HTML")
					}
				}
			}
		}
	}

	// What CI needs on GitHub.
	if !local {
		repo := c.repo()
		switch names, err := c.secrets(repo); {
		case repo == "":
			fmt.Fprintln(c.out, "  --    the checkout has no GitHub remote, so the repository's secrets are not checked")
		case errors.Is(err, errNoGH):
			fmt.Fprintf(c.out, "  --    the gh command is not installed, so the secrets of %s are not checked\n", repo)
			note("they are BUTLER_API_KEY and UNITY_LICENSE: https://github.com/%s/settings/secrets/actions", repo)
		case err != nil:
			fmt.Fprintf(c.out, "  --    the secrets of %s cannot be read: %v\n", repo, err)
		default:
			for _, s := range []struct{ name, how string }{
				{"BUTLER_API_KEY", "maestro itch key (it offers to add it)"},
				{"UNITY_LICENSE", "maestro unity secret (it gives CI the licence of maestro unity activate)"},
			} {
				if slices.Contains(names, s.name) {
					line(true, "the secret %s of %s", s.name, repo)
				} else {
					line(false, "%s has no secret %s", repo, s.name)
					note("%s", s.how)
				}
			}
		}
		if out, err := exec.Command("git", "-C", c.dir, "status", "--porcelain", "--", itch.SettingsPath).Output(); err == nil && len(strings.TrimSpace(string(out))) > 0 {
			line(false, "%s is not committed; CI uploads what is on main", itch.SettingsPath)
			note("git add %s && git commit -m \"Name the itch.io page\" && git push", itch.SettingsPath)
		}
	}
	return missing
}

// set names the page, adding the pack when the checkout lacks it.
func (c *itchCmd) set(ctx context.Context, target, channel string) int {
	t, err := itch.ValidTarget(target)
	if err != nil {
		return report(c.err, explain("%v", err))
	}
	if channel != "" {
		if err := itch.ValidChannel(channel); err != nil {
			return report(c.err, explain("%v", err))
		}
	}
	if _, err := os.Stat(filepath.Join(c.dir, filepath.FromSlash(itch.SettingsPath))); err != nil {
		p, err := conventions.Get("itch")
		if err != nil {
			return report(c.err, err)
		}
		if _, err := os.Stat(filepath.Join(c.dir, ".git")); err != nil {
			return report(c.err, explain("%s is not a checkout of a Git repository. Run this in the game's checkout, or pass --to DIR.", c.dir))
		}
		rep, err := p.Apply(c.dir, false)
		var miss *conventions.MissingError
		if errors.As(err, &miss) {
			return report(c.err, explain("%v", err))
		}
		if err != nil {
			return report(c.err, err)
		}
		if len(rep.Conflicts) > 0 {
			return report(c.err, explain("the itch pack was not added, because these files exist with other content: %s\n"+
				"Look at them, then: maestro conventions apply itch --replace", strings.Join(rep.Conflicts, ", ")))
		}
		fmt.Fprintf(c.out, "Added the itch pack: %d files, among them .github/workflows/conventions-itch.yml.\n", len(rep.Written))
	}
	if err := itch.WriteSettings(c.dir, t, channel); err != nil {
		return report(c.err, err)
	}
	s, _ := itch.ReadSettings(c.dir)
	fmt.Fprintf(c.out, "%s now uploads to %s, channel %s.\n", itch.SettingsPath, s.Target, s.Channel)
	if key, _ := readItchKey(c.setupDir); key != "" {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if games, err := c.client(key).Games(cctx); err == nil {
			if _, ok := itch.Find(games, t); !ok {
				fmt.Fprintf(c.out, "Note: the stored key cannot upload to %s. Make the page on itch.io first, or check the name.\n", t)
			}
		}
	}
	fmt.Fprintln(c.out, "\nWhat is left:")
	fmt.Fprintf(c.out, "  git add -A && git commit -m \"Publish to itch.io\" && git push    (the service may not push CI workflows)\n")
	fmt.Fprintln(c.out, "  maestro conventions enable itch                                  (so the service checks the settings too)")
	fmt.Fprintln(c.out, "  maestro itch key                                                 (if the repository has no BUTLER_API_KEY yet)")
	fmt.Fprintln(c.out, "  maestro itch test                                                (everything an upload needs)")
	return 0
}

// key asks for an API key, checks it with itch.io, stores it, and offers
// it to the repository as a secret.
func (c *itchCmd) key(ctx context.Context) int {
	key, err := askSecret(c.in, c.stdin, c.out, "itch.io API key, from https://itch.io/user/settings/api-keys (it is not shown): ")
	if err != nil {
		return report(c.err, err)
	}
	key = strings.TrimSpace(key)
	if err := itch.ValidKey(key); err != nil {
		fmt.Fprintln(c.err, "Nothing was stored.")
		return report(c.err, explain("%v", err))
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	user, cred, err := c.client(key).Who(cctx)
	if err != nil {
		fmt.Fprintln(c.err, "Nothing was stored.")
		return report(c.err, explain("itch.io did not accept the key: %v", err))
	}
	if err := writeItchKey(c.setupDir, key); err != nil {
		return report(c.err, err)
	}
	fmt.Fprintf(c.out, "Stored in %s. The key %s on itch.io.\n", itchKeyFile(c.setupDir), plain(itch.Describe(user, cred), 200))
	if s, err := itch.ReadSettings(c.dir); err == nil && s.Target != "" && user != "" && !strings.EqualFold(strings.SplitN(s.Target, "/", 2)[0], user) {
		fmt.Fprintf(c.out, "Note: the page %s is not under %s; the key can upload there only if %s is a collaborator on it.\n", s.Target, plain(user, 60), plain(user, 60))
	}
	repo := c.repo()
	if repo == "" {
		fmt.Fprintln(c.out, "For CI, add it as the repository secret BUTLER_API_KEY on GitHub (Settings, Secrets and variables, Actions).")
		return 0
	}
	ans, err := ask(c.in, c.out, fmt.Sprintf("Also make it the secret BUTLER_API_KEY of %s, for CI's uploads? [Y/n] ", repo))
	if err != nil || strings.HasPrefix(strings.ToLower(ans), "n") {
		fmt.Fprintf(c.out, "Not added. Later: gh secret set BUTLER_API_KEY --repo %s, or https://github.com/%s/settings/secrets/actions\n", repo, repo)
		return 0
	}
	if out, err := ghCommand(key, "secret", "set", "BUTLER_API_KEY", "--repo", repo, "--app", "actions"); err != nil {
		if errors.Is(err, errNoGH) {
			fmt.Fprintf(c.out, "The gh command is not installed. Add it by hand: https://github.com/%s/settings/secrets/actions (name BUTLER_API_KEY).\n", repo)
			return 0
		}
		fmt.Fprintf(c.err, "gh could not add the secret: %s\n", plain(out, 300))
		return 1
	}
	fmt.Fprintf(c.out, "The secret BUTLER_API_KEY of %s is set.\n", repo)
	return 0
}

// upload builds and uploads from this machine, with the stored key.
func (c *itchCmd) upload(ctx context.Context, target, channel string) int {
	env := os.Environ()
	if target != "" {
		t, err := itch.ValidTarget(target)
		if err != nil {
			return report(c.err, explain("--target: %v", err))
		}
		env = append(env, "ITCH_TARGET="+t)
	}
	if channel != "" {
		if err := itch.ValidChannel(channel); err != nil {
			return report(c.err, explain("--channel: %v", err))
		}
		env = append(env, "ITCH_CHANNEL="+channel)
	}
	if key, _ := readItchKey(c.setupDir); key != "" {
		env = append(env, "BUTLER_API_KEY="+key)
	}
	fmt.Fprintln(c.out, "\nBuilding for the browser and uploading: sh conventions/itch/publish.sh")
	cmd := exec.CommandContext(ctx, "sh", "conventions/itch/publish.sh")
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = c.dir, env, c.out, c.err
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(c.err, "The build or the upload failed; the reason is above.")
		return 1
	}
	return 0
}

var versionRE = regexp.MustCompile(`^v?[0-9]+(\.[0-9]+){0,3}([.+-][A-Za-z0-9.]+)?$`)
var refRE = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,100}$`)

// release starts the conventions-itch workflow by hand: CI builds the
// branch and uploads it to the page as the version.
func (c *itchCmd) release(version, ref string) int {
	if version != "" && !versionRE.MatchString(version) {
		return report(c.err, explain("%q is not a version; write it like 1.2.0", version))
	}
	if !refRE.MatchString(ref) || strings.HasPrefix(ref, "-") {
		return report(c.err, explain("%q is not a branch", ref))
	}
	repo := c.repo()
	if repo == "" {
		return report(c.err, explain("%s has no GitHub remote. Run this in a checkout of the game, or pass --to DIR.", c.dir))
	}
	if s, err := itch.ReadSettings(c.dir); err != nil || s.Target == "" {
		fmt.Fprintln(c.out, "Note: this checkout names no itch.io page; the release uses the settings on "+ref+".")
	}
	args := []string{"workflow", "run", "conventions-itch.yml", "--repo", repo, "--ref", ref}
	if version != "" {
		args = append(args, "-f", "version="+version)
	}
	out, err := ghCommand("", args...)
	if errors.Is(err, errNoGH) {
		return report(c.err, explain("the gh command is not installed (brew install gh, then gh auth login). "+
			"Or release from the Actions page: https://github.com/%s/actions/workflows/conventions-itch.yml, Run workflow", repo))
	}
	if err != nil {
		fmt.Fprintf(c.err, "gh could not start the release: %s\n", plain(out, 300))
		return 1
	}
	shown := version
	if shown == "" {
		shown = "the commit"
	}
	fmt.Fprintf(c.out, "Releasing %s of %s to itch.io, shown as %s. CI builds it and uploads it in about 15 minutes:\n", ref, repo, shown)
	fmt.Fprintf(c.out, "  https://github.com/%s/actions/workflows/conventions-itch.yml\n", repo)
	return 0
}
