package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitIn runs git in dir for a test fixture and returns its trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "user.name=Featurecheck Test", "-c", "user.email=featurecheck@example.invalid", "-c", "commit.gpgsign=false"}, args...)...) // #nosec G204 G702 -- test runs git on its own temp fixture
	command.Dir = dir
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commitFile writes path under dir and commits it, returning the new HEAD.
func commitFile(t *testing.T, dir, path, body string) string {
	t.Helper()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", path)
	gitIn(t, dir, "commit", "-q", "-m", path)
	return gitIn(t, dir, "rev-parse", "HEAD")
}

// isolateSiblingEnv clears the sibling settings a gate may have exported, so
// a case sees only what it sets.
func isolateSiblingEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{siblingsRootEnv, siblingsMatchEnv, siblingsRemoteEnv} {
		t.Setenv(name, "")
	}
	// Set, even empty, the verified heads turn the ratchet's check on; gate
	// entry always exports them. t.Setenv restores the value afterwards.
	t.Setenv(siblingsVerifiedEnv, "")
	if err := os.Unsetenv(siblingsVerifiedEnv); err != nil {
		t.Fatal(err)
	}
}

// TestSiblingsRootOverride covers CORE-4842: with BEAMFALL_SIBLINGS_ROOT set,
// the ../beamfall-* roots are read from that layout, not from beside the
// checkout, and the commit each one credits from is logged.
func TestSiblingsRootOverride(t *testing.T) {
	isolateSiblingEnv(t)
	t.Chdir(t.TempDir())
	for _, dir := range []string{"testing", "internal"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	registry := `
schemaVersion: 1
targets: [server, web]
features:
  - id: web-proven
    area: console
    summary: Proven in the web sibling.
    adr: ["0007"]
    applies: [web]
    status: shipped
`
	if err := os.WriteFile(registryPath, []byte(strings.TrimSpace(registry)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ratchet := filepath.Join("testing", "ratchet.json")
	if err := os.WriteFile(ratchet, []byte(`{"schemaVersion":1,"targets":{"web":{"minProven":1}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withScanJobs(t, []scanJob{
		{dir: "internal", ext: "_test.go", targets: []string{"server"}},
		{dir: "../beamfall-web", ext: ".test.ts", targets: []string{"web"}},
	})
	layout := t.TempDir()
	web := filepath.Join(layout, "beamfall-web")
	if err := os.MkdirAll(web, 0o750); err != nil {
		t.Fatal(err)
	}
	gitIn(t, web, "init", "-q", "-b", "main")
	head := commitFile(t, web, "src/web.test.ts", "// feature:web-proven\n")

	// Beside the checkout there is no beamfall-web, so nothing credits web.
	var stdout, stderr bytes.Buffer
	run(runOptions{ratchetPath: ratchet}, &stdout, &stderr)
	if !strings.Contains(stdout.String(), "targets present: server, web(absent)") || stderr.String() != "" {
		t.Fatalf("without the override web should be absent\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}

	t.Setenv(siblingsRootEnv, layout)
	stdout.Reset()
	stderr.Reset()
	if code := run(runOptions{ratchetPath: ratchet}, &stdout, &stderr); code != 0 {
		t.Fatalf("with the override: exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	if want := "web: applicable=1 proven=1"; !strings.Contains(stdout.String(), want) {
		t.Fatalf("stdout lacks %q:\n%s", want, stdout.String())
	}
	if want := "featurecheck: scan root " + web + " at " + head + "\n"; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr lacks %q:\n%s", want, stderr.String())
	}

	// Gate entry exports the heads it verified; a sibling that moved while
	// the gate waited for the slot is refused.
	for _, c := range []struct{ verified, want string }{
		{"beamfall-web=" + head, ""},
		{"beamfall-web=0123456789abcdef0123456789abcdef01234567", "beamfall-web moved from 0123456789abcdef0123456789abcdef01234567 to " + head},
		{"", "beamfall-web at " + web + " was not checked at gate entry"},
	} {
		t.Setenv(siblingsMatchEnv, "")
		t.Setenv(siblingsVerifiedEnv, c.verified)
		stdout.Reset()
		stderr.Reset()
		code := run(runOptions{ratchetPath: ratchet}, &stdout, &stderr)
		if c.want == "" && code != 0 || c.want != "" && (code != 1 || !strings.Contains(stderr.String(), c.want)) {
			t.Fatalf("%s=%q: exit = %d, want lacks %q\nstderr:\n%s", siblingsVerifiedEnv, c.verified, code, c.want, stderr.String())
		}
	}

	// A file added while the gate waited leaves the commit alone but would be
	// scanned, so it is refused; contains, as at gate entry, only warns.
	t.Setenv(siblingsVerifiedEnv, "beamfall-web="+head)
	if err := os.WriteFile(filepath.Join(web, "late.test.ts"), []byte("// feature:web-late\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		match string
		code  int
	}{{"", 1}, {"contains", 0}} {
		t.Setenv(siblingsMatchEnv, c.match)
		stdout.Reset()
		stderr.Reset()
		code := run(runOptions{ratchetPath: ratchet}, &stdout, &stderr)
		if code != c.code || !strings.Contains(stderr.String(), "?? late.test.ts") && !strings.Contains(stderr.String(), "warning: "+web) {
			t.Fatalf("%s=%q with a late file: exit = %d, want %d\nstderr:\n%s", siblingsMatchEnv, c.match, code, c.code, stderr.String())
		}
	}
}

// TestPresentSiblingsNamesTheRepository covers a scan root inside a sibling:
// it is checked as its repository, once.
func TestPresentSiblingsNamesTheRepository(t *testing.T) {
	layout := t.TempDir()
	if err := os.MkdirAll(filepath.Join(layout, "beamfall-apple", "Apps", "Mobile"), 0o750); err != nil {
		t.Fatal(err)
	}
	original := []scanJob{{dir: "internal"}, {dir: "../beamfall-apple/Apps/Mobile"}, {dir: "../beamfall-apple"}, {dir: "../beamfall-web"}}
	got := presentSiblings(original, resolveScanJobs(original, layout))
	if len(got) != 1 || got[0].name != "beamfall-apple" || got[0].dir != filepath.Join(layout, "beamfall-apple") {
		t.Fatalf("presentSiblings = %+v", got)
	}
}

func TestResolveScanJobsLeavesTheDefaultLayoutAlone(t *testing.T) {
	jobs := []scanJob{
		{dir: "internal"},
		{dir: "../beamfall-apple-mobile-tv", requiredUnless: "../beamfall-apple/Apps/BeamfallMobile"},
	}
	if got := resolveScanJobs(jobs, ".."); got[1].dir != jobs[1].dir || got[1].requiredUnless != jobs[1].requiredUnless {
		t.Fatalf("default root rewrote %+v", got[1])
	}
	got := resolveScanJobs(jobs, "/layout")
	if got[0].dir != "internal" || got[1].dir != "/layout/beamfall-apple-mobile-tv" || got[1].requiredUnless != "/layout/beamfall-apple/Apps/BeamfallMobile" {
		t.Fatalf("resolveScanJobs(/layout) = %+v", got)
	}
	if jobs[1].dir != "../beamfall-apple-mobile-tv" {
		t.Fatal("resolveScanJobs changed its input")
	}
}

// siblingFreshnessFixture is a remote web repository, a sibling checkout of
// it under a layout directory, and a second clone that can move remote main.
type siblingFreshnessFixture struct {
	remote, sibling, other string
}

func newSiblingFreshnessFixture(t *testing.T) siblingFreshnessFixture {
	t.Helper()
	isolateSiblingEnv(t)
	t.Chdir(t.TempDir())
	remotes := t.TempDir()
	layout := t.TempDir()
	f := siblingFreshnessFixture{
		remote:  filepath.Join(remotes, "web.git"),
		sibling: filepath.Join(layout, "beamfall-web"),
		other:   filepath.Join(t.TempDir(), "web"),
	}
	gitIn(t, remotes, "init", "-q", "--bare", "-b", "main", f.remote)
	gitIn(t, layout, "clone", "-q", f.remote, f.sibling)
	commitFile(t, f.sibling, "a.test.ts", "// first\n")
	gitIn(t, f.sibling, "push", "-q", "origin", "HEAD:refs/heads/main")
	gitIn(t, filepath.Dir(f.other), "clone", "-q", f.remote, f.other)
	t.Setenv(siblingsRootEnv, layout)
	t.Setenv(siblingsRemoteEnv, remotes+"/")
	withScanJobs(t, []scanJob{
		{dir: "internal", ext: "_test.go", targets: []string{"server"}},
		{dir: "../beamfall-web", ext: ".test.ts", targets: []string{"web"}},
		{dir: "../beamfall-web", ext: ".test.tsx", targets: []string{"web"}},
		{dir: "../beamfall-android", ext: ".kt", targets: []string{"androidtv"}},
	})
	return f
}

// advanceRemote moves remote main past the sibling's commit.
func (f siblingFreshnessFixture) advanceRemote(t *testing.T) string {
	t.Helper()
	gitIn(t, f.other, "pull", "-q", "--ff-only")
	head := commitFile(t, f.other, "b.test.ts", "// second\n")
	gitIn(t, f.other, "push", "-q", "origin", "HEAD:refs/heads/main")
	return head
}

func runFreshness(t *testing.T, match string) (int, string, string) {
	t.Helper()
	t.Setenv(siblingsMatchEnv, match)
	var stdout, stderr bytes.Buffer
	code := run(runOptions{siblingsFresh: true}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestSiblingFreshnessEqual(t *testing.T) {
	f := newSiblingFreshnessFixture(t)
	head := gitIn(t, f.sibling, "rev-parse", "HEAD")
	code, stdout, stderr := runFreshness(t, "")
	if code != 0 {
		t.Fatalf("fresh sibling: exit = %d, want 0\nstderr:\n%s", code, stderr)
	}
	// One name=sha line per sibling, though two jobs scan it; the absent
	// android root is not checked.
	if want := "beamfall-web=" + head + "\n"; stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
	if want := "featurecheck: beamfall-web at " + head + " is GitHub main\n"; !strings.Contains(stderr, want) {
		t.Fatalf("stderr lacks %q:\n%s", want, stderr)
	}

	// An untracked file would credit cells main does not have, even where
	// the checkout's git settings hide untracked files from git status.
	gitIn(t, f.sibling, "config", "status.showUntrackedFiles", "no")
	extra := filepath.Join(f.sibling, "sub", "extra.test.ts")
	if err := os.MkdirAll(filepath.Dir(extra), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extra, []byte("// feature:x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, stdout, stderr := runFreshness(t, ""); code != 1 || stdout != "" || !strings.Contains(stderr, "?? sub/extra.test.ts") {
		t.Fatalf("untracked file: exit = %d, want 1, stdout %q\nstderr:\n%s", code, stdout, stderr)
	}
	if err := os.RemoveAll(filepath.Dir(extra)); err != nil {
		t.Fatal(err)
	}

	// An ignored test is read by the scan too; ignored build output, and an
	// ignored file in a test folder with an extension no scan job reads, are
	// not.
	commitFile(t, f.sibling, ".gitignore", ".cache/\nnode_modules/\n.DS_Store\n")
	gitIn(t, f.sibling, "push", "-q", "origin", "HEAD:refs/heads/main")
	for _, path := range []string{"node_modules/dep/dep.test.ts", "tests/.DS_Store", ".cache/copied.test.ts"} {
		full := filepath.Join(f.sibling, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// feature:x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := runFreshness(t, "")
		if wantRefused := path == ".cache/copied.test.ts"; wantRefused != (code == 1) || wantRefused && !strings.Contains(stderr, "!! "+path) {
			t.Fatalf("ignored %s: exit = %d\nstderr:\n%s", path, code, stderr)
		}
	}
	if err := os.RemoveAll(filepath.Join(f.sibling, ".cache")); err != nil {
		t.Fatal(err)
	}

	// git lists an ignored nested checkout as its folder alone; the scan walks
	// into it, so it is refused. One under a skipped folder is not.
	commitFile(t, f.sibling, ".gitignore", ".cache/\nnode_modules/\n.DS_Store\n.claude/\n")
	gitIn(t, f.sibling, "push", "-q", "origin", "HEAD:refs/heads/main")
	for _, nested := range []string{"node_modules/nested/", ".claude/worktrees/x/"} {
		gitIn(t, f.sibling, "worktree", "add", "-q", "--detach", filepath.Join(f.sibling, nested))
		code, _, stderr := runFreshness(t, "")
		if wantRefused := nested == ".claude/worktrees/x/"; wantRefused != (code == 1) || wantRefused && !strings.Contains(stderr, "!! "+nested) {
			t.Fatalf("ignored nested checkout %s: exit = %d\nstderr:\n%s", nested, code, stderr)
		}
		gitIn(t, f.sibling, "worktree", "remove", "--force", filepath.Join(f.sibling, nested))
	}
	head = gitIn(t, f.sibling, "rev-parse", "HEAD")

	main := f.advanceRemote(t)
	code, _, stderr = runFreshness(t, "equal")
	if code != 1 {
		t.Fatalf("stale sibling: exit = %d, want 1\nstderr:\n%s", code, stderr)
	}
	for _, want := range []string{"featurecheck: beamfall-web: " + f.sibling + " at " + head + " is not GitHub main " + main, siblingsMatchEnv + "=contains"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

func TestSiblingFreshnessContains(t *testing.T) {
	f := newSiblingFreshnessFixture(t)
	main := f.advanceRemote(t)

	// Behind main, the sibling does not contain it, whether or not it has
	// fetched the commit.
	if code, _, stderr := runFreshness(t, "contains"); code != 1 || !strings.Contains(stderr, "does not contain GitHub main "+main) {
		t.Fatalf("unfetched main: exit = %d, want 1\nstderr:\n%s", code, stderr)
	}
	gitIn(t, f.sibling, "fetch", "-q", "origin")
	if code, _, stderr := runFreshness(t, "contains"); code != 1 {
		t.Fatalf("fetched but behind: exit = %d, want 1\nstderr:\n%s", code, stderr)
	}

	// A merge-train layout: main plus a PR commit on top.
	gitIn(t, f.sibling, "merge", "-q", "--ff-only", "origin/main")
	train := commitFile(t, f.sibling, "pr.test.ts", "// pr\n")
	if code, _, _ := runFreshness(t, "equal"); code != 1 {
		t.Fatalf("train layout under equal: exit = %d, want 1", code)
	}
	code, stdout, stderr := runFreshness(t, "contains")
	if code != 0 {
		t.Fatalf("train layout under contains: exit = %d, want 0\nstderr:\n%s", code, stderr)
	}
	if want := "beamfall-web=" + train + "\n"; stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
	if want := "featurecheck: beamfall-web at " + train + " contains GitHub main " + main; !strings.Contains(stderr, want) {
		t.Fatalf("stderr lacks %q:\n%s", want, stderr)
	}
}

// TestSiblingFreshnessDefaultLayout covers siblings beside the checkout, the
// relative ../ roots git reports as absolute paths.
func TestSiblingFreshnessDefaultLayout(t *testing.T) {
	f := newSiblingFreshnessFixture(t)
	core := filepath.Join(filepath.Dir(f.sibling), "beamfall")
	if err := os.Mkdir(core, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Chdir(core)
	for _, root := range []string{"", ".."} {
		t.Setenv(siblingsRootEnv, root)
		if code, stdout, stderr := runFreshness(t, ""); code != 0 || !strings.HasPrefix(stdout, "beamfall-web=") {
			t.Fatalf("%s=%q: exit = %d, want 0\nstdout: %q\nstderr:\n%s", siblingsRootEnv, root, code, stdout, stderr)
		}
	}
}

func TestSiblingFreshnessCannotCheck(t *testing.T) {
	f := newSiblingFreshnessFixture(t)
	if code, _, stderr := runFreshness(t, "newest"); code != 2 || !strings.Contains(stderr, "want equal or contains") {
		t.Fatalf("bad mode: exit = %d, want 2\nstderr:\n%s", code, stderr)
	}
	t.Setenv(siblingsRemoteEnv, filepath.Join(t.TempDir(), "nowhere")+"/")
	if code, _, stderr := runFreshness(t, ""); code != 2 || !strings.Contains(stderr, "beamfall-web: cannot read main from") {
		t.Fatalf("unreachable remote: exit = %d, want 2\nstderr:\n%s", code, stderr)
	}
	// A sibling directory that is not the top of a checkout is refused
	// rather than taken for the repository around it.
	if err := os.RemoveAll(filepath.Join(f.sibling, ".git")); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runFreshness(t, ""); code != 2 || !strings.Contains(stderr, "beamfall-web: cannot read the commit at") {
		t.Fatalf("plain directory: exit = %d, want 2\nstderr:\n%s", code, stderr)
	}
	if code, _, stderr := func() (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := run(runOptions{siblingsFresh: true, strict: true}, &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}(); code != 2 || !strings.Contains(stderr, "-siblings-fresh runs alone") {
		t.Fatalf("combined flags: exit = %d, want 2\nstderr:\n%s", code, stderr)
	}
}
