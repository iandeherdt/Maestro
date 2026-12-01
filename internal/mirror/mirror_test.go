package mirror

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/iandeherdt/Maestro/internal/config"
	"github.com/iandeherdt/Maestro/internal/policy"
)

var ctx = context.Background()

// lab is a bare mirror plus a workspace clone, as the sandbox would have.
type lab struct {
	t      *testing.T
	root   string
	work   string
	base   string
	mirror *Mirror
}

func (l *lab) run(dir string, args ...string) string {
	l.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "HOME="+l.root,
		"GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@example.com",
		"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		l.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (l *lab) write(rel, content string) {
	l.t.Helper()
	p := filepath.Join(l.work, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lab) commit(msg string) string {
	l.t.Helper()
	l.run(l.work, "add", "-A")
	l.run(l.work, "commit", "-q", "--allow-empty", "-m", msg)
	return l.run(l.work, "rev-parse", "HEAD")
}

// bundle writes what the export step writes.
func (l *lab) bundle(spec ...string) string {
	l.t.Helper()
	path := filepath.Join(l.root, "handoff.bundle")
	os.Remove(path)
	if len(spec) == 0 {
		spec = []string{l.base + "..HEAD"}
	}
	l.run(l.work, append([]string{"bundle", "create", "-q", path}, spec...)...)
	return path
}

func newLab(t *testing.T) *lab {
	t.Helper()
	root := t.TempDir()
	l := &lab{t: t, root: root, work: filepath.Join(root, "work")}
	seed := filepath.Join(root, "seed")
	os.MkdirAll(seed, 0o755)
	l.work = seed
	l.run(seed, "init", "-q", "-b", "main")
	l.write("README.md", "hello\n")
	l.write("src/app.go", "package app\n\nfunc A() int { return 1 }\n")
	l.write("old.txt", "remove me\n")
	l.write("notes.txt", "one\ntwo\n")
	l.write(".gitattributes", "*.txt -diff\n*.dat binary\n")
	l.base = l.commit("base")
	bare := filepath.Join(root, "mirror.git")
	l.run(root, "clone", "-q", "--bare", seed, bare)
	l.work = filepath.Join(root, "work")
	l.run(root, "clone", "-q", seed, l.work)
	l.mirror = &Mirror{Dir: bare, OwnerUID: -1, MaxBundleBytes: 1 << 20}
	return l
}

func wantRejected(t *testing.T, err error, part string) {
	t.Helper()
	var r *Rejected
	if !errors.As(err, &r) {
		t.Fatalf("got %v, want a rejection containing %q", err, part)
	}
	if !strings.Contains(r.Reason, part) {
		t.Fatalf("reason %q does not contain %q", r.Reason, part)
	}
}

var lim = Limits{MaxChangedFiles: 100, MaxDiffBytes: 1 << 20, MaxFileBytes: 1 << 20}

func byPath(d Diff) map[string]policy.Change {
	m := map[string]policy.Change{}
	for _, c := range d.Changes {
		m[c.Path] = c
	}
	return m
}

func TestImportAndDiff(t *testing.T) {
	l := newLab(t)
	l.write("src/app.go", "package app\n\nfunc A() int { return 2 }\n")
	l.write("src/new.go", "package app\n")
	l.write("notes.txt", "one\ntwo\nthree\n")
	os.Remove(filepath.Join(l.work, "old.txt"))
	first := l.commit("first change")
	l.write("run.sh", "#!/bin/sh\n")
	os.Chmod(filepath.Join(l.work, "run.sh"), 0o755)
	os.Symlink("/etc/passwd", filepath.Join(l.work, "link"))
	l.write("blob.bin", "\x00\x01\x02binary")
	l.write("odd\nname.txt", "x\n")
	second := l.commit("second change\n\nbody with \x1f a separator and a\ttab")

	imp, err := l.mirror.Import(ctx, l.bundle(), "GH-1-abc", l.base)
	if err != nil {
		t.Fatal(err)
	}
	if imp.Head != second || len(imp.Commits) != 2 || imp.Commits[0].SHA != first || imp.Commits[1].SHA != second {
		t.Fatalf("imported %+v", imp)
	}
	c := imp.Commits[1]
	if c.AuthorName != "agent" || c.AuthorEmail != "agent@example.com" || c.CommitterEmail != "agent@example.com" ||
		!strings.Contains(c.Message, "\x1f a separator") || !strings.HasPrefix(c.Message, "second change\n") {
		t.Errorf("commit record %+v", c)
	}
	if got := l.run(l.mirror.Dir, "rev-parse", IncomingRef("GH-1-abc")); got != second {
		t.Errorf("incoming ref = %s", got)
	}

	d, err := l.mirror.Diff(ctx, l.base, imp.Head, lim)
	if err != nil {
		t.Fatal(err)
	}
	got := byPath(d)
	if len(got) != 8 {
		t.Fatalf("%d changes: %v", len(got), got)
	}
	app := got["src/app.go"]
	if app.Status != 'M' || len(app.Added) != 1 || app.Added[0] != "func A() int { return 2 }" ||
		len(app.Removed) != 1 || app.Removed[0] != "func A() int { return 1 }" || app.NewSize != 39 || app.DiffBytes == 0 {
		t.Errorf("modified file: %+v", app)
	}
	if n := got["src/new.go"]; n.Status != 'A' || n.OldMode != 0 || n.NewMode != policy.ModeFile || len(n.Added) != 1 {
		t.Errorf("added file: %+v", n)
	}
	if o := got["old.txt"]; o.Status != 'D' || o.NewMode != 0 || len(o.Removed) != 1 || len(o.Added) != 0 {
		t.Errorf("deleted file: %+v", o)
	}
	// The repository marks *.txt as -diff. The lines must be read anyway.
	if n := got["notes.txt"]; len(n.Added) != 1 || n.Added[0] != "three" || n.Binary {
		t.Errorf("file hidden by an attribute: %+v", n)
	}
	if s := got["run.sh"]; s.NewMode != policy.ModeExec {
		t.Errorf("executable: %+v", s)
	}
	if s := got["link"]; s.NewMode != policy.ModeSymlink {
		t.Errorf("symlink: %+v", s)
	}
	if b := got["blob.bin"]; !b.Binary || len(b.Added) != 0 {
		t.Errorf("binary: %+v", b)
	}
	if _, ok := got["odd\nname.txt"]; !ok {
		t.Errorf("a path with a newline was not reported verbatim")
	}
	if len(d.BasePaths) != 5 {
		t.Errorf("base paths: %q", d.BasePaths)
	}

	// The policy sees what it should.
	res := policy.Evaluate(config.Policy{MaxChangedFiles: 100, MaxDiffBytes: 1 << 20, MaxFileBytes: 1 << 20, SecretScan: true},
		policy.Input{Changes: d.Changes, Commits: imp.Commits, BasePaths: d.BasePaths})
	var rules []string
	for _, f := range res.Denied {
		rules = append(rules, f.Rule)
	}
	if strings.Join(rules, ",") != "D3,D6,D8" {
		t.Errorf("policy denied %v", res.Denied)
	}
}

func TestSecretBehindAnAttributeIsFound(t *testing.T) {
	l := newLab(t)
	l.write("notes.txt", "one\ntwo\ntoken: "+"ghp_"+strings.Repeat("a1B2", 9)+"\n")
	l.write("payload.dat", "key "+"ghp_"+strings.Repeat("c3D4", 9)+"\n")
	l.commit("leak")
	imp, err := l.mirror.Import(ctx, l.bundle(), "k", l.base)
	if err != nil {
		t.Fatal(err)
	}
	d, err := l.mirror.Diff(ctx, l.base, imp.Head, lim)
	if err != nil {
		t.Fatal(err)
	}
	res := policy.Evaluate(config.Policy{MaxChangedFiles: 100, MaxDiffBytes: 1 << 20, MaxFileBytes: 1 << 20, SecretScan: true},
		policy.Input{Changes: d.Changes})
	if len(res.Denied) != 2 || res.Denied[0].Rule != "D7" || res.Denied[1].Rule != "D7" {
		t.Fatalf("denied %v", res.Denied)
	}
}

func TestImportRejections(t *testing.T) {
	t.Run("no bundle", func(t *testing.T) {
		l := newLab(t)
		_, err := l.mirror.Import(ctx, filepath.Join(l.root, "missing"), "k", l.base)
		wantRejected(t, err, "no bundle")
	})
	t.Run("symlink", func(t *testing.T) {
		l := newLab(t)
		l.write("a", "1")
		l.commit("c")
		real := l.bundle()
		link := filepath.Join(l.root, "link.bundle")
		os.Symlink(real, link)
		_, err := l.mirror.Import(ctx, link, "k", l.base)
		wantRejected(t, err, "regular file")
	})
	t.Run("fifo", func(t *testing.T) {
		l := newLab(t)
		fifo := filepath.Join(l.root, "fifo")
		if err := syscall.Mkfifo(fifo, 0o644); err != nil {
			t.Skip(err)
		}
		_, err := l.mirror.Import(ctx, fifo, "k", l.base)
		wantRejected(t, err, "regular file")
	})
	t.Run("directory", func(t *testing.T) {
		l := newLab(t)
		_, err := l.mirror.Import(ctx, l.root, "k", l.base)
		wantRejected(t, err, "regular file")
	})
	t.Run("too large", func(t *testing.T) {
		l := newLab(t)
		l.write("a", strings.Repeat("x", 100))
		l.commit("c")
		l.mirror.MaxBundleBytes = 50
		_, err := l.mirror.Import(ctx, l.bundle(), "k", l.base)
		wantRejected(t, err, "larger than")
	})
	t.Run("wrong owner", func(t *testing.T) {
		l := newLab(t)
		l.write("a", "1")
		l.commit("c")
		l.mirror.OwnerUID = os.Getuid() + 1
		_, err := l.mirror.Import(ctx, l.bundle(), "k", l.base)
		wantRejected(t, err, "not owned")
	})
	t.Run("right owner", func(t *testing.T) {
		l := newLab(t)
		l.write("a", "1")
		l.commit("c")
		l.mirror.OwnerUID = os.Getuid()
		if _, err := l.mirror.Import(ctx, l.bundle(), "k", l.base); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("garbage", func(t *testing.T) {
		l := newLab(t)
		p := filepath.Join(l.root, "junk")
		os.WriteFile(p, []byte("# v2 git bundle\nnot really\n"), 0o644)
		_, err := l.mirror.Import(ctx, p, "k", l.base)
		wantRejected(t, err, "does not verify")
	})
	t.Run("no new commits", func(t *testing.T) {
		l := newLab(t)
		_, err := l.mirror.Import(ctx, l.bundle("HEAD"), "k", l.base)
		wantRejected(t, err, "no new commits")
	})
	t.Run("unrelated history", func(t *testing.T) {
		l := newLab(t)
		l.run(l.work, "checkout", "-q", "--orphan", "evil")
		l.write("a", "1")
		l.commit("root")
		_, err := l.mirror.Import(ctx, l.bundle("HEAD"), "k", l.base)
		wantRejected(t, err, "do not build on the base")
		// The rejected head is not left in the mirror's refs.
		if out, _ := exec.Command("git", "--git-dir="+l.mirror.Dir, "for-each-ref", "refs/maestro").Output(); len(out) != 0 {
			t.Errorf("refs left behind: %s", out)
		}
	})
	t.Run("merge of foreign history", func(t *testing.T) {
		l := newLab(t)
		l.run(l.work, "checkout", "-q", "--orphan", "evil")
		l.write("foreign", "1")
		l.commit("foreign root")
		l.run(l.work, "checkout", "-q", "main")
		l.run(l.work, "-c", "user.name=agent", "-c", "user.email=agent@example.com", "merge", "-q",
			"--allow-unrelated-histories", "-m", "merge", "evil")
		_, err := l.mirror.Import(ctx, l.bundle("HEAD"), "k", l.base)
		wantRejected(t, err, "single line of history")
	})
	t.Run("merge of two local branches", func(t *testing.T) {
		l := newLab(t)
		l.run(l.work, "checkout", "-q", "-b", "side")
		l.write("side", "1")
		l.commit("side")
		l.run(l.work, "checkout", "-q", "main")
		l.write("main", "1")
		l.commit("main")
		l.run(l.work, "-c", "user.name=agent", "-c", "user.email=agent@example.com", "merge", "-q", "-m", "merge", "side")
		_, err := l.mirror.Import(ctx, l.bundle(), "k", l.base)
		wantRejected(t, err, "single line of history")
	})
	t.Run("history rewritten below the base", func(t *testing.T) {
		l := newLab(t)
		l.run(l.work, "commit", "-q", "--amend", "-m", "rewritten base")
		l.write("a", "1")
		l.commit("on top")
		_, err := l.mirror.Import(ctx, l.bundle("HEAD"), "k", l.base)
		wantRejected(t, err, "do not build on the base")
	})
	t.Run("base missing from the mirror", func(t *testing.T) {
		l := newLab(t)
		l.write("a", "1")
		hidden := l.commit("not in the mirror")
		l.write("b", "1")
		l.commit("on top")
		_, err := l.mirror.Import(ctx, l.bundle(hidden+"..HEAD"), "k", l.base)
		wantRejected(t, err, "does not verify")
	})
	t.Run("too many commits", func(t *testing.T) {
		l := newLab(t)
		for _, m := range []string{"1", "2", "3"} {
			l.commit(m)
		}
		l.mirror.MaxCommits = 2
		_, err := l.mirror.Import(ctx, l.bundle(), "k", l.base)
		wantRejected(t, err, "more than 2")
		l.mirror.MaxCommits = 3
		if _, err := l.mirror.Import(ctx, l.bundle(), "k", l.base); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("bad arguments", func(t *testing.T) {
		l := newLab(t)
		for _, key := range []string{"", "../x", "a/b", "-x", "a..b", "x.lock", "a b"} {
			if _, err := l.mirror.Import(ctx, "/dev/null", key, l.base); err == nil {
				t.Errorf("key %q accepted", key)
			}
		}
		if _, err := l.mirror.Import(ctx, "/dev/null", "k", "main"); err == nil {
			t.Error("a ref name was accepted as the base")
		}
		if _, err := l.mirror.Diff(ctx, "--output=/tmp/x", l.base, lim); err == nil {
			t.Error("an option was accepted as a commit")
		}
	})
}

func TestALaterAttemptReplacesTheHead(t *testing.T) {
	l := newLab(t)
	l.write("a", "1")
	l.commit("first try")
	if _, err := l.mirror.Import(ctx, l.bundle(), "k", l.base); err != nil {
		t.Fatal(err)
	}
	l.run(l.work, "reset", "-q", "--hard", l.base)
	l.write("b", "2")
	second := l.commit("second try")
	imp, err := l.mirror.Import(ctx, l.bundle(), "k", l.base)
	if err != nil || imp.Head != second {
		t.Fatalf("%+v %v", imp, err)
	}
}

func TestNothingInTheMirrorIsExecuted(t *testing.T) {
	l := newLab(t)
	marker := filepath.Join(l.root, "ran")
	hooks := filepath.Join(l.mirror.Dir, "hooks")
	os.MkdirAll(hooks, 0o755)
	script := "#!/bin/sh\ntouch " + marker + "\n"
	for _, name := range []string{"reference-transaction", "post-update", "pre-receive", "update"} {
		os.WriteFile(filepath.Join(hooks, name), []byte(script), 0o755)
	}
	// A diff driver and a text conversion configured in the mirror itself.
	l.run(l.mirror.Dir, "config", "diff.external", "touch "+marker)
	l.run(l.mirror.Dir, "config", "diff.x.textconv", "touch "+marker+";cat")
	l.write(".gitattributes", "*.go diff=x\n")
	l.write("src/app.go", "package app\n")
	l.commit("c")
	imp, err := l.mirror.Import(ctx, l.bundle(), "k", l.base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.mirror.Diff(ctx, l.base, imp.Head, lim); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a hook, diff driver or text conversion ran")
	}
}

func TestDiffStopsReadingAtTheLimits(t *testing.T) {
	l := newLab(t)
	l.write("big.txt", strings.Repeat("line\n", 400))
	l.write("small.txt", "s\n")
	l.write("zz.txt", "z\n")
	l.commit("c")
	imp, err := l.mirror.Import(ctx, l.bundle(), "k", l.base)
	if err != nil {
		t.Fatal(err)
	}

	d, _ := l.mirror.Diff(ctx, l.base, imp.Head, Limits{MaxChangedFiles: 2, MaxDiffBytes: 1 << 20, MaxFileBytes: 1 << 20})
	if len(d.Changes) != 3 || d.Changes[0].DiffBytes != 0 || len(d.Changes[1].Added) != 0 {
		t.Errorf("over the file count, content was still read: %+v", d.Changes)
	}

	d, _ = l.mirror.Diff(ctx, l.base, imp.Head, Limits{MaxChangedFiles: 10, MaxDiffBytes: 1 << 20, MaxFileBytes: 1000})
	got := byPath(d)
	if b := got["big.txt"]; b.NewSize != 2000 || len(b.Added) != 0 {
		t.Errorf("oversized file was loaded: size %d, %d lines", b.NewSize, len(b.Added))
	}
	if s := got["small.txt"]; len(s.Added) != 1 {
		t.Errorf("small file: %+v", s)
	}

	d, _ = l.mirror.Diff(ctx, l.base, imp.Head, Limits{MaxChangedFiles: 10, MaxDiffBytes: 500, MaxFileBytes: 1 << 20})
	var total int64
	for _, c := range d.Changes {
		total += c.DiffBytes
	}
	if total <= 500 || total > 600 {
		t.Errorf("total diff bytes = %d, want just over the limit", total)
	}
	if z := byPath(d)["zz.txt"]; len(z.Added) != 0 {
		t.Errorf("content was read after the budget was spent: %+v", z)
	}
}

func TestDiffOfBinaryPaths(t *testing.T) {
	l := newLab(t)
	l.write("Assets/Art/Kit/Barrel.fbx", "Kaydara FBX Binary  \x00"+strings.Repeat("\x01\x00", 3000))
	l.write("Assets/Art/Kit/notes.txt", strings.Repeat("line\n", 400))
	l.write("Assets/logo.png", "\x89PNG\x00"+strings.Repeat("x", 3000))
	l.commit("c")
	imp, err := l.mirror.Import(ctx, l.bundle(), "k", l.base)
	if err != nil {
		t.Fatal(err)
	}
	d, err := l.mirror.Diff(ctx, l.base, imp.Head, Limits{MaxChangedFiles: 10, MaxDiffBytes: 1 << 20, MaxFileBytes: 1000,
		BinaryPaths: []string{"Assets/Art/Kit/**"}, BinaryMaxFileBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	got := byPath(d)
	if m := got["Assets/Art/Kit/Barrel.fbx"]; !m.Binary || m.DiffBytes != 0 || m.NewSize != 6021 {
		t.Errorf("model: binary %v, diff bytes %d, size %d", m.Binary, m.DiffBytes, m.NewSize)
	}
	if n := got["Assets/Art/Kit/notes.txt"]; n.Binary || n.DiffBytes != 2000 {
		t.Errorf("a large text file in the folder must be treated as text over the limit: %+v", n)
	}
	if p := got["Assets/logo.png"]; p.Binary || p.DiffBytes != p.NewSize {
		t.Errorf("a file outside the folder is limited as before: %+v", p)
	}
}

func TestEmptyDiff(t *testing.T) {
	l := newLab(t)
	d, err := l.mirror.Diff(ctx, l.base, l.base, lim)
	if err != nil || len(d.Changes) != 0 {
		t.Fatalf("%+v %v", d, err)
	}
}

func (l *lab) remote() string {
	l.t.Helper()
	dir := filepath.Join(l.root, "remote.git")
	if _, err := os.Stat(dir); err != nil {
		l.run(l.root, "clone", "-q", "--bare", filepath.Join(l.root, "seed"), dir)
	}
	l.mirror.AllowFileRemote = true
	return dir
}

func (l *lab) importNew(file string) string {
	l.t.Helper()
	l.write(file, "x\n")
	l.commit("add " + file)
	imp, err := l.mirror.Import(ctx, l.bundle(), "k", l.base)
	if err != nil {
		l.t.Fatal(err)
	}
	return imp.Head
}

func TestPush(t *testing.T) {
	l := newLab(t)
	remote := l.remote()
	first := l.importNew("a")
	if err := l.mirror.Push(ctx, remote, "k", "maestro/gh-1", "tok"); err != nil {
		t.Fatal(err)
	}
	if got := l.run(remote, "rev-parse", "refs/heads/maestro/gh-1"); got != first {
		t.Fatalf("remote branch at %s", got)
	}
	if got := l.run(remote, "rev-parse", "refs/heads/main"); got != l.base {
		t.Fatalf("the base branch moved to %s", got)
	}
	// Pushing the same head again is a no-op.
	if err := l.mirror.Push(ctx, remote, "k", "maestro/gh-1", "tok"); err != nil {
		t.Fatal(err)
	}

	// A new attempt that rewrote its history replaces the branch.
	l.run(l.work, "reset", "-q", "--hard", l.base)
	second := l.importNew("b")
	if err := l.mirror.Push(ctx, remote, "k", "maestro/gh-1", "tok"); err != nil {
		t.Fatal(err)
	}
	if got := l.run(remote, "rev-parse", "refs/heads/maestro/gh-1"); got != second {
		t.Fatalf("remote branch at %s after the second push", got)
	}

	// Someone else pushes to the branch. The service must not overwrite it.
	l.run(remote, "update-ref", "refs/heads/maestro/gh-1", first)
	l.run(l.work, "reset", "-q", "--hard", l.base)
	l.importNew("c")
	if err := l.mirror.Push(ctx, remote, "k", "maestro/gh-1", "tok"); !errors.Is(err, ErrBranchMoved) {
		t.Fatalf("got %v", err)
	}
	if got := l.run(remote, "rev-parse", "refs/heads/maestro/gh-1"); got != first {
		t.Fatalf("someone else's commits were overwritten: %s", got)
	}
}

func TestFirstPushRefusesAnExistingBranch(t *testing.T) {
	l := newLab(t)
	remote := l.remote()
	l.run(remote, "update-ref", "refs/heads/maestro/gh-1", l.base)
	l.importNew("a")
	if err := l.mirror.Push(ctx, remote, "k", "maestro/gh-1", "tok"); !errors.Is(err, ErrBranchMoved) {
		t.Fatalf("got %v", err)
	}
	// After the record is dropped and the remote branch is gone, a push works again.
	l.run(remote, "update-ref", "-d", "refs/heads/maestro/gh-1")
	if err := l.mirror.ForgetPush(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if err := l.mirror.Push(ctx, remote, "k", "maestro/gh-1", "tok"); err != nil {
		t.Fatal(err)
	}
}

func TestPushArguments(t *testing.T) {
	l := newLab(t)
	remote := l.remote()
	l.importNew("a")
	for _, b := range []string{"", "-x", "a..b", "a b", "refs/heads/../x", "x.lock", "a/.hidden", "a//b", "a/", "feature@{1}", "a:b", "a~1"} {
		if err := l.mirror.Push(ctx, remote, "k", b, "tok"); err == nil {
			t.Errorf("branch %q accepted", b)
		}
	}
	l.mirror.AllowFileRemote = false
	for _, u := range []string{remote, "http://github.com/a/b.git", "https://user:pw@github.com/a/b.git", "ssh://git@github.com/a/b", "ext::sh -c x", "git@github.com:a/b.git"} {
		if err := l.mirror.Push(ctx, u, "k", "maestro/x", "tok"); err == nil || !strings.Contains(err.Error(), "https URL") {
			t.Errorf("remote %q: %v", u, err)
		}
	}
	if err := l.mirror.Push(ctx, "https://example.invalid/a/b.git", "other", "maestro/x", "tok"); err == nil || !strings.Contains(err.Error(), "nothing was imported") {
		t.Errorf("push without an import: %v", err)
	}
}

func TestAskpassHelperHoldsNoSecret(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "askpass")
	os.WriteFile(helper, []byte(askpass), 0o700)
	ask := func(prompt string) string {
		cmd := exec.Command(helper, prompt)
		cmd.Env = []string{"MAESTRO_PUSH_TOKEN=tok$en`x`'\""}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if got := ask("Username for 'https://github.com': "); got != "x-access-token\n" {
		t.Errorf("username %q", got)
	}
	if got := ask("Password for 'https://x-access-token@github.com': "); got != "tok$en`x`'\"\n" {
		t.Errorf("password %q", got)
	}
	if strings.Contains(askpass, "tok") && !strings.Contains(askpass, "x-access-token") {
		t.Error("unexpected helper content")
	}
}

func TestSync(t *testing.T) {
	l := newLab(t)
	remote := l.remote()
	seed := filepath.Join(l.root, "seed")
	fresh := &Mirror{Dir: filepath.Join(l.root, "state", "mirror.git"), OwnerUID: -1, AllowFileRemote: true}
	if err := fresh.Sync(ctx, remote, "tok"); err != nil {
		t.Fatal(err)
	}
	if got := l.run(fresh.Dir, "rev-parse", "refs/heads/main"); got != l.base {
		t.Fatalf("main at %s", got)
	}
	if !fresh.HasBranch(ctx, "main") || fresh.HasBranch(ctx, "develop") || fresh.HasBranch(ctx, "--all") {
		t.Fatal("HasBranch is wrong about main, develop or an option")
	}
	cfg, _ := os.ReadFile(filepath.Join(fresh.Dir, "config"))
	if strings.Contains(string(cfg), "tok") || strings.Contains(string(cfg), "remote") {
		t.Fatalf("the mirror's configuration holds the remote or the token:\n%s", cfg)
	}

	// New commits, a new branch, a tag and a deleted branch on the remote.
	l.work = seed
	l.write("more.txt", "more\n")
	next := l.commit("more")
	l.run(seed, "push", "-q", remote, "HEAD:refs/heads/main", "HEAD:refs/heads/feature", "HEAD:refs/tags/v1")
	if err := fresh.Sync(ctx, remote, "tok"); err != nil {
		t.Fatal(err)
	}
	if got := l.run(fresh.Dir, "rev-parse", "refs/heads/main", "refs/heads/feature"); got != next+"\n"+next {
		t.Fatalf("after sync: %s", got)
	}
	if out := l.run(fresh.Dir, "tag", "--list"); out != "" {
		t.Fatalf("tags were fetched: %s", out)
	}
	// The service's own refs survive a sync, and a branch deleted on the remote goes.
	l.run(fresh.Dir, "update-ref", PushedRef("k"), next)
	l.run(remote, "update-ref", "-d", "refs/heads/feature")
	if err := fresh.Sync(ctx, remote, "tok"); err != nil {
		t.Fatal(err)
	}
	if got := l.run(fresh.Dir, "for-each-ref", "--format=%(refname)"); got != "refs/heads/main\n"+PushedRef("k") {
		t.Fatalf("refs after pruning:\n%s", got)
	}
	// A branch that is to be skipped is not fetched, and one fetched by an
	// earlier version goes. A skipped branch the remote does not have is fine.
	l.run(seed, "push", "-q", remote, "HEAD:refs/heads/maestro/screenshots", "HEAD:refs/heads/maestro/GH-1")
	if err := fresh.Sync(ctx, remote, "tok"); err != nil {
		t.Fatal(err)
	}
	if err := fresh.Sync(ctx, remote, "tok", "maestro/screenshots", "maestro/absent"); err != nil {
		t.Fatal(err)
	}
	if fresh.HasBranch(ctx, "maestro/screenshots") || !fresh.HasBranch(ctx, "maestro/GH-1") {
		t.Fatalf("refs with a skipped branch:\n%s", l.run(fresh.Dir, "for-each-ref", "--format=%(refname)"))
	}
	if err := fresh.Sync(ctx, remote, "tok", "--upload-pack=x"); err == nil {
		t.Fatal("an option was accepted as a branch to skip")
	}
	left, _ := filepath.Glob(filepath.Join(fresh.Dir, "sync-*"))
	if len(left) != 0 {
		t.Fatalf("helper directories left behind: %v", left)
	}

	// Remotes that are refused.
	fresh.AllowFileRemote = false
	for _, bad := range []string{remote, "https://user:pw@example.com/a/b.git", "http://example.com/a/b.git", "ssh://example.com/a/b.git", "ext::sh -c id"} {
		if err := fresh.Sync(ctx, bad, "tok"); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	fresh.AllowFileRemote = true
	if err := fresh.Sync(ctx, filepath.Join(l.root, "nowhere.git"), "tok"); err == nil {
		t.Error("a missing remote did not fail")
	}
}

func TestMergeBase(t *testing.T) {
	l := newLab(t)
	remote := l.remote()
	seed := filepath.Join(l.root, "seed")
	sync := func() {
		t.Helper()
		if err := l.mirror.Sync(ctx, remote, "tok"); err != nil {
			t.Fatal(err)
		}
	}
	merge := func() (BaseMerge, string) {
		t.Helper()
		st, head, err := l.mirror.MergeBase(ctx, "k", "maestro/gh-1", "main", "bot", "bot@example.com")
		if err != nil {
			t.Fatal(err)
		}
		return st, head
	}
	// Nothing was pushed yet.
	if st, _ := merge(); st != BaseSkipped {
		t.Fatalf("before a push: %v", st)
	}
	l.write("a", "ticket\n")
	l.commit("ticket work")
	if _, err := l.mirror.Import(ctx, l.bundle(), "k", l.base); err != nil {
		t.Fatal(err)
	}
	if err := l.mirror.Push(ctx, remote, "k", "maestro/gh-1", "tok"); err != nil {
		t.Fatal(err)
	}
	sync()
	if st, _ := merge(); st != BaseCurrent {
		t.Fatalf("on an unchanged base: %v", st)
	}

	// The base moves on in another file: the merge is clean and is pushed.
	work := l.work
	l.work = seed
	l.write("b", "sibling\n")
	next := l.commit("a sibling merged")
	l.run(seed, "push", "-q", remote, "HEAD:refs/heads/main")
	sync()
	st, head := merge()
	if st != BaseMerged {
		t.Fatalf("on a base that moved: %v", st)
	}
	if err := l.mirror.Push(ctx, remote, "k", "maestro/gh-1", "tok"); err != nil {
		t.Fatal(err)
	}
	if got := l.run(remote, "rev-parse", "refs/heads/maestro/gh-1"); got != head {
		t.Fatalf("remote branch at %s, want the merge %s", got, head)
	}
	if got := l.run(remote, "rev-parse", head+"^2"); got != next {
		t.Fatalf("the merge's second parent is %s", got)
	}
	if got := l.run(remote, "log", "-1", "--format=%an <%ae> %s", head); got != "bot <bot@example.com> Merge main into maestro/gh-1" {
		t.Fatalf("merge commit: %s", got)
	}
	if got := l.run(remote, "ls-tree", "--name-only", head, "a", "b"); got != "a\nb" {
		t.Fatalf("merged tree: %s", got)
	}
	sync()
	if st, _ := merge(); st != BaseCurrent {
		t.Fatalf("after the merge: %v", st)
	}

	// The workspace takes the merge and the agent goes on from it: what it
	// hands in next is measured from the newest base, and is accepted.
	l.run(work, "fetch", "-q", l.mirror.Dir, "refs/heads/maestro/gh-1")
	l.run(work, "merge", "-q", "--ff-only", "FETCH_HEAD")
	l.work = work
	l.write("c", "more ticket work\n")
	after := l.commit("more ticket work")
	imp, err := l.mirror.Import(ctx, l.bundle(next+"..HEAD"), "k", next)
	if err != nil || imp.Head != after {
		t.Fatalf("import after the merge: %+v, %v", imp, err)
	}
	d, err := l.mirror.Diff(ctx, next, imp.Head, Limits{MaxChangedFiles: 10, MaxDiffBytes: 1 << 20, MaxFileBytes: 1 << 20})
	if err != nil || len(d.Changes) != 2 {
		t.Fatalf("the diff from the newest base holds %d file(s), want the ticket's 2: %v", len(d.Changes), err)
	}
	if err := l.mirror.Push(ctx, remote, "k", "maestro/gh-1", "tok"); err != nil {
		t.Fatal(err)
	}
	head = after
	sync()
	l.work = seed

	// The base changes the ticket's own file: a conflict, and nothing moves.
	l.write("a", "sibling\n")
	l.commit("a sibling changed the same file")
	l.run(seed, "push", "-q", remote, "HEAD:refs/heads/main")
	sync()
	if st, _ := merge(); st != BaseConflict {
		t.Fatalf("on a conflicting base: %v", st)
	}
	if got := l.run(l.mirror.Dir, "rev-parse", IncomingRef("k")); got != head {
		t.Fatalf("a conflict moved the imported head to %s", got)
	}

	// Someone else pushed to the branch: it is left alone.
	l.run(remote, "update-ref", "refs/heads/maestro/gh-1", next)
	sync()
	if st, _ := merge(); st != BaseSkipped {
		t.Fatalf("on a branch someone else moved: %v", st)
	}
	l.work = work
}

// A merge of the base branch is the one merge the work may hold. What was
// typed while resolving it is part of the history that is scanned.
func TestAMergeOfTheBaseIsImportedAndScanned(t *testing.T) {
	l := newLab(t)
	seed := filepath.Join(l.root, "seed")
	l.write("notes.txt", "one\ntwo by the agent\n")
	l.commit("ticket work")
	work := l.work
	l.work = seed
	l.write("notes.txt", "one\ntwo by the owner\n")
	next := l.commit("the owner changed the same line")
	l.run(l.mirror.Dir, "fetch", "-q", seed, "+refs/heads/main:refs/heads/main")
	l.work = work
	l.run(work, "fetch", "-q", seed, "main")
	cmd := exec.Command("git", "merge", "-q", "--no-edit", "FETCH_HEAD")
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "HOME="+l.root,
		"GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@example.com",
		"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@example.com")
	if err := cmd.Run(); err == nil {
		t.Fatal("the merge was expected to conflict")
	}
	l.write("notes.txt", "one\ntwo by both\nTOKEN-typed-in-the-merge\n")
	l.run(work, "add", "-A")
	l.run(work, "commit", "-q", "-m", "Merge main into the work")
	l.write("notes.txt", "one\ntwo by both\n")
	head := l.commit("take the token out again")

	imp, err := l.mirror.Import(ctx, l.bundle(next+"..HEAD"), "k", next)
	if err != nil || imp.Head != head || len(imp.Commits) != 3 {
		t.Fatalf("import: %+v, %v", imp, err)
	}
	lines, complete, err := l.mirror.HistoryAdded(ctx, next, head, 1<<20)
	if err != nil || !complete || !strings.Contains(strings.Join(lines, "\n"), "TOKEN-typed-in-the-merge") {
		t.Fatalf("the line added in the merge is not in the history: %v, complete %v, %v", lines, complete, err)
	}
	// Measured from the base before the merge, the merge brings in a
	// commit that is not below that base: refused.
	_, err = l.mirror.Import(ctx, l.bundle(l.base+"..HEAD"), "k", l.base)
	wantRejected(t, err, "single line of history")
}

func TestContainsLooksInTheTree(t *testing.T) {
	l := newLab(t)
	ctx := context.Background()
	head := strings.TrimSpace(l.run(l.work, "rev-parse", "HEAD"))
	if _, err := l.mirror.Contains(ctx, "main", []string{"A"}); err == nil {
		t.Fatal("a ref name was accepted as a commit id")
	}
	got, err := l.mirror.Contains(ctx, head, []string{"func A", "Nowhere", "", "bad\nword"})
	if err != nil {
		t.Fatal(err)
	}
	if !got["func A"] || got["Nowhere"] || len(got) != 1 {
		t.Fatalf("found %v", got)
	}
	if got, err := l.mirror.Contains(ctx, head, []string{"Nowhere"}); err != nil || len(got) != 0 {
		t.Fatalf("found %v, %v", got, err)
	}
}
