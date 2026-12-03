package conventions_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/iandeherdt/Maestro/internal/conventions"
	"github.com/iandeherdt/Maestro/internal/unity"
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
		{"", true, "no page to release to"},
		{"ITCH_TARGET=ian/my-game\n", true, "releases go to ian/my-game:html5"},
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
	// ITCH_RELEASE starts with a version.
	for content, ok := range map[string]bool{"1.2.0\n\nNew levels.\n": true, "\n  v0.3\n": true, "1.2.0-beta.1\n": true, "soon\n": false, "1.2; rm -rf /\n": false} {
		dir := itchCheckout(t, "")
		os.WriteFile(filepath.Join(dir, "ITCH_RELEASE"), []byte(content), 0o644)
		out, err := runIn(dir, nil, "sh", "conventions/itch/verify.sh")
		if (err == nil) != ok {
			t.Errorf("ITCH_RELEASE %q: err %v\n%s", content, err, out)
		}
		if ok && !strings.Contains(out, "asks for version") {
			t.Errorf("ITCH_RELEASE %q:\n%s", content, out)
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

// CI gets the licence of the Maestro machine as one secret, which the
// unity pack's env.sh unpacks into the home directory; a plain licence
// file still works.
func TestUnityLicenceFromSecret(t *testing.T) {
	dir := itchCheckout(t, "")
	os.MkdirAll(filepath.Join(dir, "ProjectSettings"), 0o755)
	os.WriteFile(filepath.Join(dir, "ProjectSettings", "ProjectVersion.txt"), []byte("m_EditorVersion: 6000.5.8f1\n"), 0o644)
	editor := t.TempDir()
	os.MkdirAll(filepath.Join(editor, "Editor"), 0o755)
	os.WriteFile(filepath.Join(editor, "Editor", "Unity"), []byte("#!/bin/sh\n"), 0o755)

	store := unity.Store{Dir: t.TempDir()}
	store.Save(map[string][]byte{".config/unity3d/Unity/licenses/UnityEntitlementLicense.xml": []byte("<entitlement/>")})
	bundle, err := store.Bundle()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ secret, file, want string }{
		{bundle, ".config/unity3d/Unity/licenses/UnityEntitlementLicense.xml", "<entitlement/>"},
		{"<License>x</License>", ".local/share/unity3d/Unity/Unity_lic.ulf", "<License>x</License>"},
	} {
		home := t.TempDir()
		out, err := runIn(dir, []string{"HOME=" + home, "UNITY_PATH=" + editor, "UNITY_LICENSE=" + c.secret},
			"sh", "-c", ". conventions/unity/env.sh && licence")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if raw, _ := os.ReadFile(filepath.Join(home, c.file)); string(raw) != c.want {
			t.Errorf("%s: %q", c.file, raw)
		}
	}
}

// apply --replace brings a pack's files up to date but keeps the
// project's own settings.sh, such as the itch.io page.
func TestReplaceKeepsTheSettings(t *testing.T) {
	dir := itchCheckout(t, "ITCH_TARGET=ian/my-game\n")
	os.MkdirAll(filepath.Join(dir, "ProjectSettings"), 0o755)
	os.WriteFile(filepath.Join(dir, "ProjectSettings", "ProjectVersion.txt"), []byte("m_EditorVersion: 6000.5.8f1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "conventions/itch/push.sh"), []byte("old\n"), 0o644)
	p, _ := Get("itch")
	rep, err := p.Apply(dir, false)
	if err != nil || len(rep.Conflicts) != 1 || rep.Conflicts[0] != "conventions/itch/push.sh" {
		t.Fatalf("without --replace: %+v %v", rep, err)
	}
	rep, err = p.Apply(dir, true)
	if err != nil || len(rep.Kept) != 1 || rep.Kept[0] != "conventions/itch/settings.sh" {
		t.Fatalf("with --replace: %+v %v", rep, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "conventions/itch/settings.sh")); !strings.Contains(string(raw), "ITCH_TARGET=ian/my-game") {
		t.Fatalf("the settings were replaced:\n%s", raw)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "conventions/itch/push.sh")); string(raw) == "old\n" {
		t.Fatal("push.sh was not replaced")
	}
	if !IsSettings("conventions/klad/settings.sh") || IsSettings("conventions/klad/env.sh") {
		t.Fatal("IsSettings")
	}
}
