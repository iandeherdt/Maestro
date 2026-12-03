package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iandeherdt/Maestro/internal/setup"
)

const testItchKey = "abcdefghijklmnopqrstuvwxyz0123456789ABCD"

// scopedKey, when set, is a key the fake itch.io limits to wharf.
var scopedKey string

// fakeItch is itch.io's API for one key, with the user ian and his pages.
func fakeItch(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if scopedKey != "" && r.Header.Get("Authorization") == "Bearer "+scopedKey {
			if r.URL.Path == "/credentials/info" {
				w.Write([]byte(`{"type":"key","scopes":["wharf"]}`))
				return
			}
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"errors":["api key does not permit ` + "`profile:me`" + `"]}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testItchKey {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"errors":["invalid key"]}`))
			return
		}
		switch r.URL.Path {
		case "/credentials/info":
			w.Write([]byte(`{"type":"key"}`))
		case "/profile":
			w.Write([]byte(`{"user":{"username":"ian"}}`))
		case "/profile/games":
			w.Write([]byte(`{"games":[{"id":1,"title":"My Game","url":"https://ian.itch.io/my-game","type":"html"},
				{"id":2,"title":"Old","url":"https://ian.itch.io/old","type":"default","published":true}]}`))
		}
	}))
	t.Cleanup(srv.Close)
	old := itchBase
	itchBase = srv.URL
	t.Cleanup(func() { itchBase = old })
}

// fakeGH records the gh calls and answers the secrets given.
func fakeGH(t *testing.T, secrets ...string) *[]string {
	t.Helper()
	var calls []string
	old := ghCommand
	ghCommand = func(stdin string, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " ")+" <"+stdin)
		if args[0] == "secret" && args[1] == "list" {
			return strings.Join(secrets, "\n"), nil
		}
		return "", nil
	}
	t.Cleanup(func() { ghCommand = old })
	return &calls
}

// unityCheckout is a Git checkout of a Unity project with the unity pack.
func unityCheckout(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	exec.Command("git", "init", "-q", dir).Run()
	exec.Command("git", "-C", dir, "remote", "add", "origin", "https://github.com/ian/my-game.git").Run()
	os.MkdirAll(filepath.Join(dir, "ProjectSettings"), 0o755)
	os.WriteFile(filepath.Join(dir, "ProjectSettings", "ProjectVersion.txt"), []byte("m_EditorVersion: 6000.5.8f1\n"), 0o644)
	var out strings.Builder
	if code := runConventions([]string{"apply", "unity", "--to", dir}, &out, &out); code != 0 {
		t.Fatalf("apply unity: %s", out.String())
	}
	return dir
}

func itchRun(t *testing.T, stdin string, args ...string) (int, string) {
	t.Helper()
	var out strings.Builder
	code := runItch(args, strings.NewReader(stdin), &out, &out)
	return code, out.String()
}

func TestItchSetKeyAndTest(t *testing.T) {
	fakeItch(t)
	calls := fakeGH(t, "UNITY_LICENSE")
	dir := unityCheckout(t)
	setupDir := t.TempDir()
	t.Setenv("BUTLER_API_KEY", "")
	flags := []string{"--dir", setupDir, "--to", dir}

	// Nothing yet.
	if code, out := itchRun(t, "", append([]string{"test"}, flags...)...); code != 1 || !strings.Contains(out, "the itch pack is not in this checkout") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	// set adds the pack and names the page, from its address too.
	code, out := itchRun(t, "", append([]string{"set", "https://ian.itch.io/my-game"}, flags...)...)
	if code != 0 || !strings.Contains(out, "Added the itch pack") || !strings.Contains(out, "uploads to ian/my-game, channel html5") {
		t.Fatalf("set: exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".github/workflows/conventions-itch.yml")); err != nil {
		t.Fatal("the workflow was not written")
	}
	if code, out := itchRun(t, "", append([]string{"set", "not a page"}, flags...)...); code == 0 || !strings.Contains(out, "USER/GAME") {
		t.Fatalf("a bad page: exit %d:\n%s", code, out)
	}

	// A bad key is not stored; a good one is, and goes to GitHub.
	if code, out := itchRun(t, "wrong-but-long-enough-key-000000\n", append([]string{"key"}, flags...)...); code == 0 || !strings.Contains(out, "invalid key") {
		t.Fatalf("a bad key: exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(itchKeyFile(setupDir)); err == nil {
		t.Fatal("a bad key was stored")
	}
	code, out = itchRun(t, testItchKey+"\ny\n", append([]string{"key"}, flags...)...)
	if code != 0 || !strings.Contains(out, "acts as ian") || !strings.Contains(out, "secret BUTLER_API_KEY of ian/my-game is set") {
		t.Fatalf("key: exit %d:\n%s", code, out)
	}
	if info, err := os.Stat(itchKeyFile(setupDir)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the key file: %v %v", info, err)
	}
	if last := (*calls)[len(*calls)-1]; last != "secret set BUTLER_API_KEY --repo ian/my-game --app actions <"+testItchKey {
		t.Fatalf("gh: %s", last)
	}

	// The test names what is missing: the secret and the commit.
	code, out = itchRun(t, "", append([]string{"test"}, flags...)...)
	for _, want := range []string{"ok    the page: ian/my-game, channel html5", "ok    the API key acts as ian", `ok    ian/my-game is "My Game", a draft`,
		"todo  ian/my-game has no secret BUTLER_API_KEY", "ok    the secret UNITY_LICENSE", "todo  conventions/itch/settings.sh is not committed"} {
		if !strings.Contains(out, want) {
			t.Errorf("test: no %q in:\n%s", want, out)
		}
	}
	if code != 1 {
		t.Errorf("test with something missing: exit %d", code)
	}

	// A page that is not HTML, or not the key's.
	itchRun(t, "", append([]string{"set", "ian/old"}, flags...)...)
	if _, out := itchRun(t, "", append([]string{"test"}, flags...)...); !strings.Contains(out, `Kind of project is "default", not HTML`) {
		t.Errorf("a page that is not HTML:\n%s", out)
	}
	itchRun(t, "", append([]string{"set", "ian/nope"}, flags...)...)
	if _, out := itchRun(t, "", append([]string{"test"}, flags...)...); !strings.Contains(out, "ian/nope is not a page that ian can upload to") {
		t.Errorf("a page that is not there:\n%s", out)
	}

	// The upload runs publish.sh with the key, and with --target.
	itchRun(t, "", append([]string{"set", "ian/my-game"}, flags...)...)
	os.WriteFile(filepath.Join(dir, "conventions/itch/publish.sh"), []byte("echo \"publish $BUTLER_API_KEY $ITCH_TARGET\"\n"), 0o755)
	code, out = itchRun(t, "", append([]string{"test", "--upload", "--target", "ian/test-page"}, flags...)...)
	if code != 0 || !strings.Contains(out, "publish "+testItchKey+" ian/test-page") {
		t.Fatalf("upload: exit %d:\n%s", code, out)
	}

	// A key limited to other scopes is good: it is stored, and the page
	// is not checked.
	scopedKey = testItchKey[:30] + "SCOPED0000"
	code, out = itchRun(t, scopedKey+"\nn\n", append([]string{"key"}, flags...)...)
	if code != 0 || !strings.Contains(out, "is limited to wharf") {
		t.Fatalf("a scoped key: exit %d:\n%s", code, out)
	}
	_, out = itchRun(t, "", append([]string{"test"}, flags...)...)
	if !strings.Contains(out, "ok    the API key is limited to wharf") || !strings.Contains(out, "lacks the scope profile:games") || strings.Contains(out, "does not accept") {
		t.Fatalf("test with a scoped key:\n%s", out)
	}

	if code, out := itchRun(t, "", append([]string{"remove"}, flags...)...); code != 0 || !strings.Contains(out, "removed") {
		t.Fatalf("remove: %s", out)
	}
	if _, err := os.Stat(itchKeyFile(setupDir)); err == nil {
		t.Fatal("the key is still there")
	}
}

// In `maestro new`, a Unity game is asked about itch.io once; the answer
// is kept, and "itch" joins the packs.
func TestNewGameItchStep(t *testing.T) {
	fakeItch(t)
	fakeGH(t, "UNITY_LICENSE")
	dir := unityCheckout(t)
	t.Setenv("GIT_AUTHOR_NAME", "T")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "T")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
	exec.Command("git", "-C", dir, "add", "-A").Run()
	exec.Command("git", "-C", dir, "commit", "-qm", "start").Run()
	g := &game{setupDir: t.TempDir(), engine: "unity", dir: dir}
	step := &gameItch{g}
	if st, _ := step.Check(t.Context(), nil); st.Done {
		t.Fatal("done before it was asked")
	}
	var out strings.Builder
	in := strings.NewReader("y\nhttps://ian.itch.io/my-game\n" + testItchKey + "\ny\n")
	ui := setup.NewUI(in, &out)
	g.rawIn, g.stdout, g.stderr = in, &out, &out
	if err := step.Run(t.Context(), ui, nil); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if st, _ := step.Check(t.Context(), nil); !st.Done || !strings.Contains(st.Detail, "ian/my-game:html5") {
		t.Fatalf("not done after the run: %+v\n%s", st, out.String())
	}
	if !strings.Contains(strings.Join(g.packs(), ","), "itch") {
		t.Errorf("packs: %v", g.packs())
	}
	if log, _ := exec.Command("git", "-C", dir, "log", "-1", "--format=%s").Output(); strings.TrimSpace(string(log)) != "Publish to itch.io" {
		t.Errorf("commit: %q", log)
	}

	// No: asked once, and done.
	g2 := &game{setupDir: t.TempDir(), engine: "unity", dir: dir}
	out.Reset()
	if err := (&gameItch{g2}).Run(t.Context(), setup.NewUI(strings.NewReader("n\n"), &out), nil); err != nil {
		t.Fatal(err)
	}
	if st, _ := (&gameItch{g2}).Check(t.Context(), nil); !st.Done || g2.itch != "no" || strings.Contains(strings.Join(g2.packs(), ","), "itch") {
		t.Fatalf("no: %+v %v", st, g2.packs())
	}
	// Godot games are not asked.
	if st, _ := (&gameItch{&game{engine: "godot"}}).Check(t.Context(), nil); !st.Done {
		t.Fatal("a Godot game was asked")
	}
}

func TestUnitySecret(t *testing.T) {
	calls := fakeGH(t)
	setupDir := t.TempDir()
	var out strings.Builder
	if code := runUnity([]string{"secret", "--dir", setupDir, "--repo", "ian/my-game"}, strings.NewReader(""), &out, &out); code == 0 || !strings.Contains(out.String(), "maestro unity activate") {
		t.Fatalf("without a licence: %d\n%s", code, out.String())
	}
	unityStore(setupDir).Save(map[string][]byte{".config/unity3d/Unity/licenses/UnityEntitlementLicense.xml": []byte("<e/>")})
	out.Reset()
	if code := runUnity([]string{"secret", "--dir", setupDir, "--repo", "ian/my-game"}, strings.NewReader(""), &out, &out); code != 0 {
		t.Fatalf("%d\n%s", code, out.String())
	}
	last := (*calls)[len(*calls)-1]
	if !strings.HasPrefix(last, "secret set UNITY_LICENSE --repo ian/my-game --app actions <maestro-unity-licence-v1:") {
		t.Fatalf("gh: %s", last)
	}
}

func TestItchRelease(t *testing.T) {
	calls := fakeGH(t)
	dir := unityCheckout(t)
	flags := []string{"--dir", t.TempDir(), "--to", dir}
	code, out := itchRun(t, "", append([]string{"release", "1.2.0"}, flags...)...)
	if code != 0 || !strings.Contains(out, "shown as 1.2.0") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if last := (*calls)[len(*calls)-1]; last != "workflow run conventions-itch.yml --repo ian/my-game --ref main -f version=1.2.0 <" {
		t.Fatalf("gh: %s", last)
	}
	itchRun(t, "", append([]string{"release"}, flags...)...)
	if last := (*calls)[len(*calls)-1]; last != "workflow run conventions-itch.yml --repo ian/my-game --ref main <" {
		t.Fatalf("gh without a version: %s", last)
	}
	for _, bad := range [][]string{{"release", "soon"}, {"release", "1.0", "--ref", "-x"}} {
		if code, _ := itchRun(t, "", append(bad, flags...)...); code == 0 {
			t.Errorf("%v was accepted", bad)
		}
	}
}
