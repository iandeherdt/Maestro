package gate

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iandeherdt/Maestro/internal/config"
	"github.com/iandeherdt/Maestro/internal/hostcheck"
)

// startWork marks the repository's head as where the work started, as the
// sandbox does, and commits files on top of it as the agent's change.
func (l *local) startWork(files map[string]string) {
	l.t.Helper()
	l.git("add", "-A")
	l.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "base")
	out, err := runIn(l.repo, "git", "rev-parse", "HEAD")
	if err != nil {
		l.t.Fatal(err)
	}
	os.WriteFile(filepath.Join(l.repo, ".git", "maestro-base"), []byte(out), 0o644)
	for name, text := range files {
		p := filepath.Join(l.repo, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o644)
	}
	l.git("add", "-A")
	l.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "change")
}

func runIn(dir string, name string, args ...string) (string, error) {
	cmd := execCommand(name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

const setupsBefore = `using UnityEngine;
public static class MaestroShotSetups
{
    public static float CorridorWithEnemy() { return 1f; }
    static IEnumerator Later(int n) { yield break; }
}
`

const setupsAfter = `using UnityEngine;
public static class MaestroShotSetups
{
    public static float CorridorWithEnemy() { return 1f; }
    static IEnumerator Later(int n) { yield break; }
    // The banner of the first level.
    public static float HudLevelBanner() { return 2f; }
    static float WinScreen() => 1f;
    static IEnumerator Helper(float wait) { yield break; }
}
`

// When the agent names no picture, the set-ups its change added are
// shown, and not the set-ups earlier changes wrote: those would give every
// pull request the same pictures. They also reach the command as
// SHOT_CHANGED, for when the names the agent gave match nothing.
func TestTheSetupsTheChangeAddedAreShownWhenNothingIsNamed(t *testing.T) {
	l := newLocal(t)
	os.MkdirAll(filepath.Join(l.repo, "Assets", "Editor"), 0o755)
	os.WriteFile(filepath.Join(l.repo, "Assets", "Editor", "MaestroShotSetups.cs"), []byte(setupsBefore), 0o644)
	l.startWork(map[string]string{"Assets/Editor/MaestroShotSetups.cs": setupsAfter})
	good := base64.StdEncoding.EncodeToString(picture(40, 30))
	g := l.gates(config.Screenshots{Command: `printf %s '` + good + `' | base64 -d > "$SCREENSHOT_DIR/show $(printf %s "$SHOT_SHOW" | tr '|' '+') changed $(printf %s "$SHOT_CHANGED" | tr '|' '+').png"`})
	shots, note := g.screenshots(ctx, "GH-1")
	if len(shots) != 1 || shots[0].Caption != "show HudLevelBannerWinScreen changed HudLevelBannerWinScreen" {
		t.Fatalf("shots %+v, note %q", shots, note)
	}
	// What the agent named still comes first.
	g.Show("GH-1", []string{"HudBanner"})
	if shots, _ = g.screenshots(ctx, "GH-1"); len(shots) != 1 || shots[0].Caption != "show HudBanner changed HudLevelBannerWinScreen" {
		t.Fatalf("shots %+v", shots)
	}
}

// On this machine's Unity too.
func TestTheChangedSetupsReachTheEditorOfThisMachine(t *testing.T) {
	l := newLocal(t)
	os.MkdirAll(filepath.Join(l.repo, "Assets", "Editor"), 0o755)
	os.WriteFile(filepath.Join(l.repo, "Assets", "Editor", "MaestroShotSetups.cs"), []byte(setupsBefore), 0o644)
	l.startWork(map[string]string{"Assets/Editor/MaestroShotSetups.cs": setupsAfter})
	cfg := &config.Config{Screenshots: config.Screenshots{Command: "sh conventions/unity/previews.sh", TimeoutMS: 60000},
		Unity: config.Unity{Editor: "/x/Unity"}}
	h := &fakeHost{pics: []hostcheck.Picture{{Name: "1-HudLevelBanner.png", Data: picture(40, 30)}}}
	g := &Gates{Config: func() *config.Config { return cfg }, Launcher: l, Host: h, heads: map[string]string{"GH-1": headA}}
	g.screenshots(ctx, "GH-1")
	want := "shots|/x/Unity|GH-1|" + headA + "|sh conventions/unity/previews.sh|HudLevelBanner|WinScreen|changed:HudLevelBanner|WinScreen"
	if len(h.calls) != 1 || h.calls[0] != want {
		t.Fatalf("calls %v", h.calls)
	}
}

// fakeBlender stands in for the blender pack's previews.sh: one picture
// per generator the change touched, named as the real one names them.
const fakeBlender = `set -eu
. conventions/blender/settings.sh
dir=${1:-$SCREENSHOT_DIR}
for f in $(git diff --name-only "$(cat .git/maestro-base)" -- "$ART_SOURCE"); do
  n=$(basename "$f" .py)
  printf %s "$PIC" | base64 -d > "$dir/$n-front.png"
  printf %s "$PIC" | base64 -d > "$dir/$n-top.png"
done
`

// With the blender pack on, the renders of the generators the change
// touched come first, and the project's own pictures follow. They are
// named after the generator and the picture, so the agent's report can
// cite them.
func TestBlenderRendersOfTheChangeComeFirst(t *testing.T) {
	l := newLocal(t, "grep")
	good := base64.StdEncoding.EncodeToString(picture(40, 30))
	os.MkdirAll(filepath.Join(l.repo, "conventions", "blender"), 0o755)
	os.WriteFile(filepath.Join(l.repo, "conventions", "blender", "previews.sh"), []byte("PIC='"+good+"'\n"+fakeBlender), 0o644)
	os.WriteFile(filepath.Join(l.repo, "conventions", "blender", "settings.sh"), []byte("ART_SOURCE=art/blender\nART_OUTPUT=art/models\n"), 0o644)
	os.MkdirAll(filepath.Join(l.repo, "art", "blender"), 0o755)
	os.WriteFile(filepath.Join(l.repo, "art", "blender", "crate.py"), []byte("# crate\n"), 0o644)
	l.startWork(map[string]string{"art/blender/fp_arms.py": "# arms\n"})

	cfg := &config.Config{Screenshots: config.Screenshots{TimeoutMS: 60000,
		Command: `printf %s '` + good + `' | base64 -d > "$SCREENSHOT_DIR/1-Main.png"`}, Conventions: []string{"unity", "blender"}}
	g := &Gates{Config: func() *config.Config { return cfg }, Launcher: l}
	shots, note := g.screenshots(ctx, "GH-1")
	var got []string
	for _, s := range shots {
		got = append(got, s.Caption)
	}
	if strings.Join(got, ",") != "fp_arms-front,fp_arms-top,1-Main" || note != "" {
		t.Fatalf("shots %v, note %q", got, note)
	}

	// Without the pack, or with its previews as the project's own command,
	// there is no second pass.
	cfg.Conventions = []string{"unity"}
	if shots, _ := g.screenshots(ctx, "GH-1"); len(shots) != 1 {
		t.Fatalf("%d shots without the blender pack", len(shots))
	}
	cfg.Conventions = []string{"blender"}
	cfg.Screenshots.Command = "sh conventions/blender/previews.sh"
	if shots, _ := g.screenshots(ctx, "GH-1"); len(shots) != 2 {
		t.Fatalf("%d shots with the previews as the command", len(shots))
	}

	// Only the renders when the project's command wrote nothing, and no
	// note that it did not.
	cfg.Screenshots.Command = "true"
	if shots, note := g.screenshots(ctx, "GH-1"); len(shots) != 2 || note != "" {
		t.Fatalf("%d shots, note %q", len(shots), note)
	}
}

// A change that touches no generator gets no renders: the game's own
// pictures are about the rest of it.
func TestNoBlenderRendersWithoutAChangedGenerator(t *testing.T) {
	l := newLocal(t, "grep")
	good := base64.StdEncoding.EncodeToString(picture(40, 30))
	os.MkdirAll(filepath.Join(l.repo, "conventions", "blender"), 0o755)
	os.WriteFile(filepath.Join(l.repo, "conventions", "blender", "previews.sh"), []byte("PIC='"+good+"'\nprintf %s \"$PIC\" | base64 -d > \"$1/all-front.png\"\n"), 0o644)
	os.WriteFile(filepath.Join(l.repo, "conventions", "blender", "settings.sh"), []byte("ART_SOURCE=art/blender\n"), 0o644)
	l.startWork(map[string]string{"Assets/Scripts/Hud.cs": "class Hud {}\n"})
	cfg := &config.Config{Screenshots: config.Screenshots{TimeoutMS: 60000,
		Command: `printf %s '` + good + `' | base64 -d > "$SCREENSHOT_DIR/1-Main.png"`}, Conventions: []string{"unity", "blender"}}
	g := &Gates{Config: func() *config.Config { return cfg }, Launcher: l}
	shots, note := g.screenshots(ctx, "GH-1")
	if len(shots) != 1 || shots[0].Caption != "1-Main" || note != "" {
		t.Fatalf("shots %+v, note %q", shots, note)
	}
}

// Many renders leave room for the project's own pictures.
func TestBlenderRendersLeaveRoomForTheGame(t *testing.T) {
	l := newLocal(t, "grep")
	good := base64.StdEncoding.EncodeToString(picture(40, 30))
	os.MkdirAll(filepath.Join(l.repo, "conventions", "blender"), 0o755)
	os.WriteFile(filepath.Join(l.repo, "conventions", "blender", "previews.sh"), []byte("PIC='"+good+"'\n"+fakeBlender), 0o644)
	os.WriteFile(filepath.Join(l.repo, "conventions", "blender", "settings.sh"), []byte("ART_SOURCE=art/blender\n"), 0o644)
	l.startWork(map[string]string{"art/blender/a.py": "#\n", "art/blender/b.py": "#\n", "art/blender/c.py": "#\n"})
	cfg := &config.Config{Screenshots: config.Screenshots{TimeoutMS: 60000,
		Command: `for n in 1 2 3; do printf %s '` + good + `' | base64 -d > "$SCREENSHOT_DIR/$n-Game.png"; done`}, Conventions: []string{"blender"}}
	g := &Gates{Config: func() *config.Config { return cfg }, Launcher: l}
	shots, _ := g.screenshots(ctx, "GH-1")
	var got []string
	for _, s := range shots {
		got = append(got, s.Caption)
	}
	if strings.Join(got, ",") != "a-front,a-top,b-front,b-top,1-Game,2-Game" {
		t.Fatalf("shots %v", got)
	}
}

var execCommand = exec.Command
