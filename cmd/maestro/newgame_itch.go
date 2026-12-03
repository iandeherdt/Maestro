package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/iandeherdt/Maestro/internal/conventions"
	"github.com/iandeherdt/Maestro/internal/itch"
	"github.com/iandeherdt/Maestro/internal/setup"
)

// ---- 7b. itch.io

// gameItch asks whether the game goes on itch.io and, if so, adds the itch
// pack, names the page, and gives the key to this machine and to CI. Only
// Unity games: the pack builds with Unity.
type gameItch struct{ *game }

func (*gameItch) Title() string { return "Publish to itch.io, playable in the browser" }

// itchFiles are the paths the step commits.
var itchFiles = []string{"conventions/itch", ".github/workflows/conventions-itch.yml", ".gitignore"}

func (s *gameItch) Check(_ context.Context, _ *setup.State) (setup.Status, error) {
	switch {
	case s.engine != "unity":
		return setup.Status{Done: true, Detail: "Only for Unity games, for now."}, nil
	case s.itch == "no":
		return setup.Status{Done: true, Detail: "Not published to itch.io. Later: maestro itch set USER/GAME, in the game's folder."}, nil
	case s.itch == "":
		return setup.Status{Detail: "CI can build the game for the browser on every push to main and upload it to your itch.io page with butler."}, nil
	}
	st, err := itch.ReadSettings(s.dir)
	if err != nil || st.Target == "" {
		return setup.Status{Detail: "The itch.io page is not named yet."}, nil
	}
	if out, err := s.git(append([]string{"status", "--porcelain", "--"}, itchFiles...)...); err != nil || out != "" {
		return setup.Status{Detail: "The itch.io settings are not committed and pushed yet."}, nil
	}
	if key, _ := readItchKey(s.setupDir); key == "" {
		return setup.Status{Detail: "There is no itch.io API key on this machine yet."}, nil
	}
	return setup.Status{Done: true, Detail: fmt.Sprintf("Main is uploaded to %s:%s. Check it any time: maestro itch test", st.Target, st.Channel)}, nil
}

func (s *gameItch) Run(ctx context.Context, ui *setup.UI, st *setup.State) error {
	if s.itch == "" {
		ok, err := ui.Confirm("  Publish the game on itch.io, playable in the browser? (You can add it later with `maestro itch set`.)")
		if err != nil {
			return err
		}
		s.itch = map[bool]string{true: "yes", false: "no"}[ok]
		if err := s.save(); err != nil {
			return err
		}
		if !ok {
			return nil
		}
	}

	// The pack.
	if _, err := os.Stat(filepath.Join(s.dir, filepath.FromSlash(itch.SettingsPath))); err != nil {
		p, err := conventions.Get("itch")
		if err != nil {
			return err
		}
		rep, err := p.Apply(s.dir, false)
		if err != nil {
			return err
		}
		if len(rep.Conflicts) > 0 {
			return explain("the itch pack was not added, because these files exist with other content: %s\n"+
				"Look at them, then run in the game's folder: maestro conventions apply itch --replace", strings.Join(rep.Conflicts, ", "))
		}
		ui.Say("  Added the itch pack: the upload scripts in conventions/itch/ and the workflow conventions-itch.")
	}

	// The page.
	cur, err := itch.ReadSettings(s.dir)
	if err != nil {
		return err
	}
	if cur.Target == "" {
		ui.Say("  Make the page on itch.io first if it is not there: Dashboard, Create new project, Kind of project: HTML.")
		ui.Say("  Keep it a draft; you publish it after the first upload.")
		ans, err := ui.Ask("  The page's address, https://USER.itch.io/GAME (or USER/GAME)", "", func(v string) error {
			_, err := itch.ValidTarget(v)
			return err
		})
		if err != nil {
			return err
		}
		t, _ := itch.ValidTarget(ans)
		if err := itch.WriteSettings(s.dir, t, ""); err != nil {
			return err
		}
		cur, _ = itch.ReadSettings(s.dir)
	}

	// The key, here and in CI.
	key, _ := readItchKey(s.setupDir)
	for key == "" {
		ui.Say("  Make an API key at https://itch.io/user/settings/api-keys (Generate new API key).")
		ui.Say("  It is kept on this machine, readable by you only, and as a secret of the repository for CI; never by the agent.")
		k, err := askSecret(ui.In, s.rawIn, ui.Out, "  itch.io API key (it is not shown): ")
		if err != nil {
			return err
		}
		k = strings.TrimSpace(k)
		if err := itch.ValidKey(k); err != nil {
			ui.Say("  %v", err)
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		user, cred, err := (&itch.Client{Base: itchBase, Key: k}).Who(cctx)
		cancel()
		if err != nil {
			ui.Say("  itch.io did not accept it: %v", err)
			continue
		}
		if err := writeItchKey(s.setupDir, k); err != nil {
			return err
		}
		ui.Say("  Stored. It %s on itch.io.", plain(itch.Describe(user, cred), 200))
		key = k
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	games, err := (&itch.Client{Base: itchBase, Key: key}).Games(cctx)
	cancel()
	if err == nil {
		if g, ok := itch.Find(games, cur.Target); !ok {
			ui.Say("  Note: the key cannot upload to %s yet. Make the page on itch.io (or fix the name with `maestro itch set`).", cur.Target)
		} else if g.Type != "html" {
			ui.Say("  Note: %s is not of the kind HTML yet; set Kind of project to HTML on itch.io, or it will not play in the browser.", cur.Target)
		}
	}
	if s.repo != "" {
		names, err := (&itchCmd{dir: s.dir}).secrets(s.repo)
		switch {
		case errors.Is(err, errNoGH):
			ui.Say("  Add the key as the secret BUTLER_API_KEY at https://github.com/%s/settings/secrets/actions", s.repo)
		case err != nil:
			ui.Say("  The repository's secrets cannot be read (%v). Add BUTLER_API_KEY by hand: https://github.com/%s/settings/secrets/actions", err, s.repo)
		default:
			if !slices.Contains(names, "BUTLER_API_KEY") {
				if out, err := ghCommand(key, "secret", "set", "BUTLER_API_KEY", "--repo", s.repo, "--app", "actions"); err != nil {
					ui.Say("  gh could not add the secret BUTLER_API_KEY: %s", plain(out, 200))
				} else {
					ui.Say("  The secret BUTLER_API_KEY of %s is set.", s.repo)
				}
			}
			if !slices.Contains(names, "UNITY_LICENSE") {
				if value, err := unityStore(s.setupDir).Bundle(); err == nil {
					if out, err := ghCommand(value, "secret", "set", "UNITY_LICENSE", "--repo", s.repo, "--app", "actions"); err != nil {
						ui.Say("  gh could not add the secret UNITY_LICENSE: %s", plain(out, 200))
					} else {
						ui.Say("  The secret UNITY_LICENSE of %s holds this machine's Unity licence, for CI's build.", s.repo)
					}
				} else {
					ui.Say("  CI also needs a Unity licence to build. After the licence step below, run in the game's folder:")
					ui.Say("  maestro unity secret. Until then the upload job says so and uploads nothing.")
				}
			}
		}
	}

	// Commit and push the pack and the settings.
	if out, err := s.git(append([]string{"status", "--porcelain", "--"}, itchFiles...)...); err == nil && out != "" {
		ok, err := ui.Confirm(fmt.Sprintf("  Commit the itch.io files and push them, so CI uploads main to %s:%s?", cur.Target, cur.Channel))
		if err != nil {
			return err
		}
		if !ok {
			return setup.ErrAborted
		}
		var paths []string
		for _, p := range itchFiles {
			if _, err := os.Stat(filepath.Join(s.dir, filepath.FromSlash(p))); err == nil {
				paths = append(paths, p)
			}
		}
		if out, err := s.git(append([]string{"add", "--"}, paths...)...); err != nil {
			return fmt.Errorf("git add: %v: %s", err, out)
		}
		if out, err := s.git(append([]string{"commit", "-q", "-m", "Publish to itch.io", "--"}, paths...)...); err != nil {
			return fmt.Errorf("git commit: %v: %s", err, out)
		}
		if s.repo != "" {
			if err := s.interactive("git", "push", "origin", "HEAD"); err != nil {
				return explain("the push did not succeed. Fix what Git said above and run `maestro new` again")
			}
		}
	}
	ui.Say("  After the first upload, open the page's Edit screen once: tick \"This file will be played in the browser\"")
	ui.Say("  on the %s upload, set the viewport size, and publish. Check everything any time: maestro itch test", cur.Channel)
	return nil
}
