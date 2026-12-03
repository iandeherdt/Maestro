package conventions_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/iandeherdt/Maestro/internal/conventions"
)

// itchCheckout writes the unity and itch packs into a new checkout, with
// the given settings line appended to the itch settings.
func itchCheckout(t *testing.T, settings string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range []string{"unity", "itch"} {
		p, err := Get(n)
		if err != nil {
			t.Fatal(err)
		}
		files, err := p.Files()
		if err != nil {
			t.Fatal(err)
		}
		for name, raw := range files {
			os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755)
			os.WriteFile(filepath.Join(dir, name), raw, 0o644)
		}
	}
	f, _ := os.OpenFile(filepath.Join(dir, "conventions/itch/settings.sh"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(settings)
	f.Close()
	return dir
}

func runIn(dir string, env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestItchSettings(t *testing.T) {
	for _, c := range []struct {
		settings string
		ok       bool
		want     string
	}{
		{"", true, "publishing is off"},
		{"ITCH_TARGET=ian/my-game\n", true, "uploaded to ian/my-game:html5"},
		{"ITCH_TARGET=ian/my_game\nITCH_CHANNEL=web-beta\n", true, "ian/my_game:web-beta"},
		{"ITCH_TARGET=my-game\n", false, "must be USER/GAME"},
		{"ITCH_TARGET=https://ian.itch.io/my-game\n", false, "must be USER/GAME"},
		{"ITCH_TARGET='ian/my game'\n", false, "must be USER/GAME"},
		{"ITCH_CHANNEL='html5 ; rm'\n", false, "ITCH_CHANNEL"},
		{"ITCH_BUILD_DIR=../out\n", false, "ITCH_BUILD_DIR"},
		{"ITCH_BUILD_DIR=/tmp/out\n", false, "ITCH_BUILD_DIR"},
		{"BUTLER_VERSION=LATEST\n", false, "BUTLER_VERSION"},
	} {
		dir := itchCheckout(t, c.settings)
		out, err := runIn(dir, nil, "sh", "conventions/itch/verify.sh")
		if (err == nil) != c.ok || !strings.Contains(out, c.want) {
			t.Errorf("settings %q: err %v, output:\n%s", c.settings, err, out)
		}
	}
	// The unity pack's scripts are needed for the build.
	dir := itchCheckout(t, "")
	os.Remove(filepath.Join(dir, "conventions/unity/env.sh"))
	if out, err := runIn(dir, nil, "sh", "conventions/itch/check.sh"); err == nil || !strings.Contains(out, "apply unity itch") {
		t.Errorf("without the unity pack: %v\n%s", err, out)
	}
}

func TestItchPush(t *testing.T) {
	dir := itchCheckout(t, "ITCH_TARGET=ian/my-game\n")
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "butler"), []byte("#!/bin/sh\necho \"$@\" >> \""+bin+"/calls\"\n"), 0o755)
	path := []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "ITCH_VERSION=1.2.3"}

	if out, err := runIn(dir, append(path, "BUTLER_API_KEY="), "sh", "conventions/itch/push.sh"); err == nil || !strings.Contains(out, "BUTLER_API_KEY is not set") {
		t.Fatalf("without a key: %v\n%s", err, out)
	}
	key := append(path, "BUTLER_API_KEY=k3y-0f-1tch-t35t")
	if out, err := runIn(dir, key, "sh", "conventions/itch/push.sh"); err == nil || !strings.Contains(out, "no build in Builds/itch/html5") {
		t.Fatalf("without a build: %v\n%s", err, out)
	}
	os.MkdirAll(filepath.Join(dir, "Builds/itch/html5"), 0o755)
	os.WriteFile(filepath.Join(dir, "Builds/itch/html5/index.html"), []byte("<html>"), 0o644)
	out, err := runIn(dir, key, "sh", "conventions/itch/push.sh")
	if err != nil || !strings.Contains(out, "https://ian.itch.io/my-game") {
		t.Fatalf("%v\n%s", err, out)
	}
	calls, _ := os.ReadFile(filepath.Join(bin, "calls"))
	if want := "version\npush --if-changed --userversion 1.2.3 Builds/itch/html5 ian/my-game:html5\n"; string(calls) != want {
		t.Fatalf("butler was called with:\n%s", calls)
	}
	// A target set outside wins over the settings, and is checked too.
	if out, err := runIn(dir, append(key, "ITCH_TARGET=not a target"), "sh", "conventions/itch/push.sh"); err == nil || !strings.Contains(out, "USER/GAME") {
		t.Fatalf("a bad target from outside: %v\n%s", err, out)
	}
	// The key never reaches a file of the checkout.
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if raw, _ := os.ReadFile(p); strings.Contains(string(raw), "k3y-0f-1tch-t35t") {
				t.Errorf("the key is in %s", p)
			}
		}
		return nil
	})
}
