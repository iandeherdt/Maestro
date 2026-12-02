package gate

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iandeherdt/Maestro/internal/config"
	"github.com/iandeherdt/Maestro/internal/sandbox"
	"github.com/iandeherdt/Maestro/internal/worker"
)

// Screenshots (SPEC 24). The service takes them itself, in the sandbox and
// without network, from exactly the commits that passed verify. The agent
// has no part in it, but it wrote the code the pictures show.
//
// A picture leaves the sandbox as text on standard output, one step per
// picture, so no new directory is shared with the sandbox. The service
// decodes it and writes it again: what is uploaded holds pixels only.

const (
	// maxShotBytes is the largest file taken out of the sandbox. With
	// base64 it stays below the launcher's cap on standard output.
	maxShotBytes  = 700 << 10
	maxShotPixels = 24_000_000
	maxShotSide   = 12000
	collectTime   = time.Minute
)

// shotDir is where the pictures are written: next to the repository, so
// that they are never committed. It is emptied first, because the agent
// can write there too.
const shotDir = `d="$(dirname "$PWD")/screenshots"
`

const pagesScript = `set -u
` + shotDir + `{ rm -rf "$d" && mkdir -p "$d"; } || exit 2
w="$1"; h="$2"; start="$3"; asked="$4"; shift 4
if [ -n "$start" ]; then
  ( sh -c "$start" >"$d/.start.log" 2>&1 & )
fi
browser=""
for b in chromium chromium-browser google-chrome chrome; do
  if command -v "$b" >/dev/null 2>&1; then browser="$b"; break; fi
done
if [ -z "$browser" ]; then echo "NO_BROWSER"; exit 3; fi
i=0
for page in "$@"; do
  i=$((i+1))
  case "$page" in
    http://*)
      n=0
      until node -e 'fetch(process.argv[1]).then(()=>process.exit(0),()=>process.exit(1))' "$page" 2>/dev/null; do
        n=$((n+1))
        if [ "$n" -ge 90 ]; then echo "NO_ANSWER $i"; exit 4; fi
        sleep 1
      done
      url="$page" ;;
    *)
      if [ ! -f "$page" ]; then
        # A page the agent asked for that is not there is left out; the
        # pages of the settings must be there.
        if [ "$i" -le "$asked" ]; then continue; fi
        echo "NO_FILE $i"; exit 5
      fi
      url="file://$PWD/$page" ;;
  esac
  "$browser" --headless --no-sandbox --disable-gpu --disable-dev-shm-usage --hide-scrollbars \
    --window-size="$w,$h" --virtual-time-budget=4000 --user-data-dir="/tmp/browser-$i" \
    --screenshot="$d/$i.png" "$url" >/dev/null 2>&1
  if [ ! -s "$d/$i.png" ]; then
    rm -f "$d/$i.png"
    if [ "$i" -le "$asked" ]; then continue; fi
    echo "NO_PICTURE $i"; exit 6
  fi
done
`

const commandScript = `set -u
` + shotDir + `{ rm -rf "$d" && mkdir -p "$d"; } || exit 2
SCREENSHOT_DIR="$d"; export SCREENSHOT_DIR
SHOT_SHOW="${2:-}"; export SHOT_SHOW
SHOT_CHANGED="${3:-}"; export SHOT_CHANGED
sh -c "$1"
`

// changedSetupsScript prints the picture set-ups of a game that the
// change adds or renames: static methods without parameters in a file
// named MaestroShotSetups, on the lines the change adds since the work
// started. They are what the change is about when the agent named no
// picture that exists, and the service passes them on as SHOT_CHANGED.
const changedSetupsScript = `set -u
[ -f .git/maestro-base ] || exit 0
git -c core.hooksPath=/dev/null -c core.fsmonitor=false diff -U0 --no-color --no-ext-diff "$(cat .git/maestro-base)" -- '*MaestroShotSetups*.cs' 2>/dev/null |
  sed -n 's/^+[^+].*[[:space:]]static[[:space:]][^=(]*[[:space:]]\([A-Za-z_][A-Za-z0-9_]*\)[[:space:]]*([[:space:]]*).*/\1/p' | head -n 20
`

// artScript renders the Blender generators the change touched, with the
// blender pack's own previews.sh, into the pictures' folder. It renders
// nothing when the change touched no generator: the game's own pictures
// are about the rest of the change.
const artScript = `set -u
` + shotDir + `{ rm -rf "$d" && mkdir -p "$d"; } || exit 2
[ -f conventions/blender/previews.sh ] && [ -f conventions/blender/settings.sh ] && [ -f .git/maestro-base ] || exit 0
src="$(. conventions/blender/settings.sh >/dev/null 2>&1; printf %s "${ART_SOURCE:-}")"
[ -n "$src" ] || exit 0
n="$(git -c core.hooksPath=/dev/null -c core.fsmonitor=false diff --name-only "$(cat .git/maestro-base)" -- "$src" 2>/dev/null | grep -c '[.]py$')"
[ "$n" -gt 0 ] || exit 0
SCREENSHOT_DIR="$d"; export SCREENSHOT_DIR
sh conventions/blender/previews.sh "$d"
`

// maxArtShots is how many Blender renders are shown when the project's own
// pictures are taken too; with fewer of those, more renders fill up.
const maxArtShots = 4

// collectScript prints the n-th picture: its name, its size and its
// content. Nothing is printed when there is no n-th picture.
const collectScript = `set -u
` + shotDir + `f="$(find "$d" -maxdepth 1 -type f -name '*.png' 2>/dev/null | LC_ALL=C sort | sed -n "$1p")"
[ -n "$f" ] || exit 0
basename "$f"
wc -c < "$f"
head -c "$2" "$f" | base64 | tr -d '\n'
`

// tidyScript puts the repository back as it was exported. A command that
// builds the site may have left files behind, and they must not turn up in
// a later commit.
const tidyScript = `set -u
G="git -c core.hooksPath=/dev/null -c core.fsmonitor=false"
$G reset --quiet --hard
$G clean --quiet -fd
` + shotDir + `rm -rf "$d"
`

func (g *Gates) step(ctx context.Context, key string, timeout time.Duration, argv ...string) (sandbox.Result, error) {
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// The verify step is the one for commands of the repository that run
	// without the agent's login.
	return g.Launcher.Run(sctx, sandbox.Request{
		Step: sandbox.StepVerify, WorkspaceKey: key, Argv: argv, NetworkProfile: sandbox.NetNone,
		Limits: sandbox.Limits{TimeoutMS: timeout.Milliseconds()},
	}, nil)
}

var captionRE = regexp.MustCompile(`[^A-Za-z0-9._ -]`)

// screenshots never fails the work: what goes wrong is told in the note,
// which ends up in the pull request.
func (g *Gates) screenshots(ctx context.Context, key string) ([]worker.Screenshot, string) {
	return g.shoot(ctx, key, g.Config().Screenshots)
}

// shoot takes the pictures that cfg asks for, after the renders of the
// Blender generators the change touched when the blender pack is on.
func (g *Gates) shoot(ctx context.Context, key string, cfg config.Screenshots) ([]worker.Screenshot, string) {
	defer func() {
		tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), collectTime)
		defer cancel()
		g.step(tctx, key, collectTime, "sh", "-c", tidyScript)
	}()
	art, artNote := g.art(ctx, key, cfg)
	if ctx.Err() != nil {
		return nil, ""
	}
	shots, note := g.shootProject(ctx, key, cfg)
	if len(art) == 0 {
		return shots, joinNotes(artNote, note)
	}
	// The renders first: on an art ticket they are what changed. The
	// project's own pictures keep some room, and what they leave is
	// filled with more renders.
	n := min(len(art), maxArtShots)
	out := append(append([]worker.Screenshot{}, art[:n]...), shots...)
	if len(out) > config.MaxScreenshots {
		out = out[:config.MaxScreenshots]
	}
	for _, s := range art[n:] {
		if len(out) == config.MaxScreenshots {
			break
		}
		out = append(out, s)
	}
	if len(shots) == 0 && strings.HasPrefix(note, "No screenshots: the command wrote no PNG file") {
		note = ""
	}
	return out, joinNotes(artNote, note)
}

func joinNotes(a, b string) string {
	if a != "" && b != "" {
		return a + " " + b
	}
	return a + b
}

// art renders the Blender generators the change touched, in the sandbox,
// where the blender pack put Blender. Only when the pack is on and the
// project's own command is not that pack's previews already.
func (g *Gates) art(ctx context.Context, key string, cfg config.Screenshots) ([]worker.Screenshot, string) {
	if !slices.Contains(g.Config().Conventions, "blender") || strings.Contains(cfg.Command, "conventions/blender/previews.sh") {
		return nil, ""
	}
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	res, err := g.step(ctx, key, timeout, "sh", "-c", artScript)
	switch {
	case ctx.Err() != nil:
		return nil, ""
	case err != nil:
		return nil, fmt.Sprintf("No renders of the Blender generators: they did not finish within %s, or the sandbox could not be started.", timeout)
	case res.ExitStatus != 0:
		if g.Log != nil {
			g.Log.Warn("blender previews failed", "workspace", key, "status", res.ExitStatus, "output", outputTail(res.Stderr, res.Stdout))
		}
		return nil, fmt.Sprintf("No renders of the Blender generators: conventions/blender/previews.sh exited with status %d.", res.ExitStatus)
	}
	shots, left, err := g.collect(ctx, key, nil)
	if err != nil {
		return shots, "Some renders of the Blender generators could not be read from the sandbox."
	}
	if len(left) > 0 {
		return shots, "Renders left out: " + strings.Join(left, "; ") + "."
	}
	return shots, ""
}

// changedSetups are the picture set-ups the change added, from the
// service's own diff in the sandbox.
func (g *Gates) changedSetups(ctx context.Context, key string) []string {
	res, err := g.step(ctx, key, collectTime, "sh", "-c", changedSetupsScript)
	if err != nil || res.ExitStatus != 0 {
		return nil
	}
	var out []string
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		l = strings.TrimSpace(l)
		if setupNameRE.MatchString(l) && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

var setupNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,79}$`)

// shootProject takes the pictures of the project's screenshots setting.
func (g *Gates) shootProject(ctx context.Context, key string, cfg config.Screenshots) ([]worker.Screenshot, string) {
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	show := g.shows(key)
	asked := 0
	if len(cfg.Pages) > 0 {
		cfg.Pages, asked = withShown(cfg.Pages, show)
	}
	var changed []string
	if len(cfg.Pages) == 0 {
		changed = g.changedSetups(ctx, key)
		if len(show) == 0 {
			// The agent named nothing: what the change added is what it
			// is about, rather than the set-ups of earlier changes.
			show = changed
		}
	}
	if len(cfg.Pages) == 0 && g.Host != nil && g.Config().Unity.Editor != "" {
		return g.shootHere(ctx, key, cfg, show, changed)
	}

	argv := []string{"sh", "-c", commandScript, "sh", cfg.Command, strings.Join(show, "|"), strings.Join(changed, "|")}
	if len(cfg.Pages) > 0 {
		argv = append([]string{"sh", "-c", pagesScript, "sh",
			strconv.FormatInt(cfg.Width, 10), strconv.FormatInt(cfg.Height, 10), cfg.Start, strconv.Itoa(asked)}, cfg.Pages...)
	}
	res, err := g.step(ctx, key, timeout, argv...)
	switch {
	case ctx.Err() != nil:
		return nil, ""
	case err != nil:
		return nil, fmt.Sprintf("No screenshots: taking them did not finish within %s, or the sandbox could not be started.", timeout)
	case res.ExitStatus != 0:
		note := "No screenshots: " + reason(cfg, res)
		if len(cfg.Pages) == 0 {
			note += g.logFailure(key, res.ExitStatus, outputTail(res.Stderr, res.Stdout))
		}
		return nil, note
	}

	shots, left, err := g.collect(ctx, key, cfg.Pages)
	if err != nil {
		return shots, "Some screenshots could not be read from the sandbox."
	}
	return shots, leftNote(shots, left)
}

var errCollect = errors.New("a picture could not be read from the sandbox")

// collect reads the pictures a step left in the sandbox, in the order of
// their names. With pages, the names are the numbers of the pages.
func (g *Gates) collect(ctx context.Context, key string, pages []string) ([]worker.Screenshot, []string, error) {
	var shots []worker.Screenshot
	var left []string
	for n := 1; n <= config.MaxScreenshots+1; n++ {
		res, err := g.step(ctx, key, collectTime, "sh", "-c", collectScript, "sh", strconv.Itoa(n), strconv.Itoa(maxShotBytes))
		if err != nil || res.ExitStatus != 0 {
			return shots, left, errCollect
		}
		lines := strings.SplitN(strings.TrimSpace(string(res.Stdout)), "\n", 3)
		if len(lines) < 3 {
			break
		}
		if n > config.MaxScreenshots {
			left = append(left, fmt.Sprintf("only the first %d are shown", config.MaxScreenshots))
			break
		}
		caption := strings.TrimSpace(captionRE.ReplaceAllString(strings.TrimSuffix(lines[0], ".png"), ""))
		if r := []rune(caption); len(r) > 60 {
			caption = string(r[:60])
		}
		if len(pages) > 0 {
			// The name is a number the script chose; the caption is the
			// page from the settings.
			i, err := strconv.Atoi(caption)
			if err != nil || i < 1 || i > len(pages) {
				continue
			}
			caption = pages[i-1]
		}
		if caption == "" {
			caption = "screenshot " + strconv.Itoa(n)
		}
		size, _ := strconv.Atoi(strings.TrimSpace(lines[1]))
		if size > maxShotBytes {
			left = append(left, fmt.Sprintf("%q is larger than %d KB", caption, maxShotBytes>>10))
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[2]))
		clean, ok := repaint(raw)
		if err != nil || !ok {
			left = append(left, fmt.Sprintf("%q is not a PNG picture of a usable size", caption))
			continue
		}
		shots = append(shots, worker.Screenshot{Caption: caption, PNG: clean})
	}
	return shots, left, nil
}

func leftNote(shots []worker.Screenshot, left []string) string {
	if len(left) > 0 {
		return "Left out: " + strings.Join(left, "; ") + "."
	} else if len(shots) == 0 {
		return "No screenshots: the command wrote no PNG file into $SCREENSHOT_DIR."
	}
	return ""
}

// logFailure puts the last lines of a screenshot command that failed in
// the service's log and says so for the pull request. The lines are text
// from code the agent may have changed, so they do not go into the pull
// request. The operator reads them in the log.
func (g *Gates) logFailure(key string, status int, lines string) string {
	if g.Log == nil {
		return ""
	}
	g.Log.Warn("screenshots.command failed", "workspace", key, "status", status, "output", lines)
	return " Its last lines are in the service log of worker " + code(g.Config().Worker.Name) +
		": search it for `screenshots.command failed`."
}

// shootHere runs the screenshots command on this machine, with the Unity
// Editor of unity.editor, against the commit the export step produced:
// the Editor for Linux in the sandbox crashes where it runs emulated,
// which is how it runs on a Mac with Apple silicon.
func (g *Gates) shootHere(ctx context.Context, key string, cfg config.Screenshots, show, changed []string) ([]worker.Screenshot, string) {
	g.mu.Lock()
	head := g.heads[key]
	g.mu.Unlock()
	if head == "" {
		var err error
		if head, _, err = g.export(ctx, key); err != nil {
			return nil, "No screenshots: the work could not be exported for Unity on this machine."
		}
	}
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, pics, err := g.Host.Shots(sctx, g.Config().Unity.Editor, key, head, cfg.Command, strings.Join(show, "|"), strings.Join(changed, "|"), maxShotBytes)
	switch {
	case ctx.Err() != nil:
		return nil, ""
	case sctx.Err() != nil:
		return nil, fmt.Sprintf("No screenshots: taking them did not finish within %s.", timeout)
	case err != nil:
		if g.Log != nil {
			g.Log.Warn("screenshots on this machine", "workspace", key, "error", err)
		}
		return nil, "No screenshots: Unity on this machine could not be started for them. The reason is in the service log of worker " +
			code(g.Config().Worker.Name) + ": search it for `screenshots on this machine`."
	case res.ExitStatus != 0:
		return nil, fmt.Sprintf("No screenshots: screenshots.command exited with status %d.", res.ExitStatus) +
			g.logFailure(key, res.ExitStatus, outputTail(nil, res.Output))
	}
	var shots []worker.Screenshot
	var left []string
	for i, p := range pics {
		if len(shots) == config.MaxScreenshots {
			left = append(left, fmt.Sprintf("only the first %d are shown", config.MaxScreenshots))
			break
		}
		caption := strings.TrimSpace(captionRE.ReplaceAllString(strings.TrimSuffix(p.Name, ".png"), ""))
		if r := []rune(caption); len(r) > 60 {
			caption = string(r[:60])
		}
		if caption == "" {
			caption = "screenshot " + strconv.Itoa(i+1)
		}
		if p.TooBig {
			left = append(left, fmt.Sprintf("%q is larger than %d KB", caption, maxShotBytes>>10))
			continue
		}
		clean, ok := repaint(p.Data)
		if !ok {
			left = append(left, fmt.Sprintf("%q is not a PNG picture of a usable size", caption))
			continue
		}
		shots = append(shots, worker.Screenshot{Caption: caption, PNG: clean})
	}
	return shots, leftNote(shots, left)
}

// pageFileRE is a file the browser can show as a page.
var pageFileRE = regexp.MustCompile(`(?i)^[A-Za-z0-9_][A-Za-z0-9_./-]*\.(html?|svg)$`)

// withShown puts the pages the agent asked for (MAESTRO_SHOW) in front of
// the configured ones, at most config.MaxScreenshots in all. A path that
// starts with "/" is a page of the site, on the address of the first
// configured page that is one; anything else is a file of the
// repository. The worker has checked the shape of each.
func withShown(pages, show []string) ([]string, int) {
	origin := ""
	for _, p := range pages {
		if u, err := url.Parse(p); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			origin = u.Scheme + "://" + u.Host
			break
		}
	}
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] && len(out) < config.MaxScreenshots {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, s := range show {
		switch {
		case strings.Contains(s, "://") || strings.Contains(s, ".."):
		case strings.HasPrefix(s, "/") && origin != "":
			add(origin + s)
		case strings.HasPrefix(s, "/") && pageFileRE.MatchString(s[1:]):
			add(s[1:])
		case pageFileRE.MatchString(s):
			add(s)
		}
	}
	asked := len(out)
	for _, p := range pages {
		add(p)
	}
	return out, asked
}

// reason turns a failed step into words. The output of the step is not
// quoted: it is the sandbox's text.
func reason(cfg config.Screenshots, res sandbox.Result) string {
	if len(cfg.Pages) == 0 {
		return fmt.Sprintf("screenshots.command exited with status %d.", res.ExitStatus)
	}
	word, arg, _ := strings.Cut(strings.TrimSpace(lastLine(res.Stdout)), " ")
	page := "a page"
	if i, err := strconv.Atoi(arg); err == nil && i >= 1 && i <= len(cfg.Pages) {
		page = fmt.Sprintf("%q", cfg.Pages[i-1])
	}
	switch word {
	case "NO_BROWSER":
		return "the sandbox image has no browser. Run `maestro image` again; it adds one when screenshots.pages is set or the design stage is on."
	case "NO_ANSWER":
		return "nothing answered at " + page + " within 90 seconds. Check screenshots.start."
	case "NO_FILE":
		return page + " is not a file in the repository."
	case "NO_PICTURE":
		return "the browser could not show " + page + "."
	}
	return fmt.Sprintf("taking them stopped with status %d.", res.ExitStatus)
}

// outputTail is the last lines of a step's output, at most 2 KB, with
// control characters other than line breaks taken out.
func outputTail(stderr, stdout []byte) string {
	text := strings.TrimSpace(string(stderr))
	if text == "" {
		text = strings.TrimSpace(string(stdout))
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	text = strings.Join(lines, "\n")
	if len(text) > 2048 {
		text = text[len(text)-2048:]
	}
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || (r >= 0x20 && r != 0x7f) {
			return r
		}
		return -1
	}, text)
}

// code is s in inline code, for a pull request.
func code(s string) string { return "`" + strings.ReplaceAll(s, "`", "'") + "`" }

func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return lines[len(lines)-1]
}

// repaint decodes a PNG and encodes it again. Text chunks, trailing data
// and anything else that is not a pixel does not survive that.
func repaint(raw []byte) ([]byte, bool) {
	if len(raw) > maxShotBytes {
		return nil, false
	}
	// The size is read first, so that a small file that claims to be a
	// huge picture is never unpacked.
	c, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || c.Width < 1 || c.Height < 1 || c.Width > maxShotSide || c.Height > maxShotSide || c.Width*c.Height > maxShotPixels {
		return nil, false
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, false
	}
	var out bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, img); err != nil {
		return nil, false
	}
	return out.Bytes(), true
}
