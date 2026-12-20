package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Sibling client checkouts credit feature cells, so a stale one credits or
// misses cells that GitHub main does not (CORE-4842). These settings choose
// where the siblings live and how fresh they must be.
const (
	// siblingsRootEnv names the directory holding the beamfall-* siblings,
	// as the workspace's script/fresh-siblings.sh lays them out. Unset, they
	// sit beside this checkout (..).
	siblingsRootEnv = "BEAMFALL_SIBLINGS_ROOT"
	// siblingsMatchEnv is "equal" (the default): each sibling's HEAD must be
	// GitHub main. "contains" accepts a HEAD that has GitHub main as an
	// ancestor, for a merge-train layout of main plus PR merges.
	siblingsMatchEnv = "BEAMFALL_SIBLINGS_MATCH"
	// siblingsRemoteEnv replaces the remote URL prefix; a sibling's URL is the
	// prefix, its folder name without "beamfall-", and ".git".
	siblingsRemoteEnv     = "BEAMFALL_SIBLINGS_REMOTE_PREFIX"
	defaultSiblingsRemote = "git@github.com:beamfall/"
	siblingDirPrefix      = "../"
	// siblingsVerifiedEnv holds the name=sha lines -siblings-fresh printed.
	// tools/gate/gate-entry.sh exports it before waiting for the gate slot, so
	// the ratchet refuses a sibling that moved while the gate waited.
	siblingsVerifiedEnv = "BEAMFALL_SIBLINGS_VERIFIED"
	// remoteTimeout bounds one ls-remote, so a stalled connection or an SSH
	// prompt fails the check instead of hanging gate entry.
	remoteTimeout = 60 * time.Second
)

// siblingsRoot is the directory the ../beamfall-* scan roots resolve in.
func siblingsRoot() string {
	if root := os.Getenv(siblingsRootEnv); root != "" {
		return root
	}
	return ".."
}

// resolveSiblingPath moves a ../ path under root. Other paths are unchanged,
// and so is every path when root is the default.
func resolveSiblingPath(path, root string) string {
	if root == ".." || !strings.HasPrefix(path, siblingDirPrefix) {
		return path
	}
	return filepath.Join(root, strings.TrimPrefix(path, siblingDirPrefix))
}

// resolveScanJobs returns jobs with their sibling roots under root.
func resolveScanJobs(jobs []scanJob, root string) []scanJob {
	resolved := make([]scanJob, len(jobs))
	for i, job := range jobs {
		job.dir = resolveSiblingPath(job.dir, root)
		if job.requiredUnless != "" {
			job.requiredUnless = resolveSiblingPath(job.requiredUnless, root)
		}
		resolved[i] = job
	}
	return resolved
}

// sibling is one present sibling scan root.
type sibling struct {
	dir  string   // the path the scan reads
	name string   // the folder name, such as beamfall-web
	exts []string // the file extensions the scan jobs read there
}

// presentSiblings lists, once each and sorted by name, the sibling roots that
// exist. original holds the jobs before resolveScanJobs, whose ../ prefix
// marks a sibling.
func presentSiblings(original, resolved []scanJob) []sibling {
	seen := map[string]int{}
	var present []sibling
	for i, job := range resolved {
		if !strings.HasPrefix(original[i].dir, siblingDirPrefix) {
			continue
		}
		if _, err := os.Stat(job.dir); err != nil {
			continue
		}
		// The repository is the first folder after ../, even for a scan root
		// inside it.
		name, _, _ := strings.Cut(strings.TrimPrefix(original[i].dir, siblingDirPrefix), "/")
		top := siblingTop(job.dir, original[i].dir, name)
		if at, ok := seen[top]; ok {
			present[at].exts = append(present[at].exts, job.ext)
			continue
		}
		seen[top] = len(present)
		present = append(present, sibling{dir: top, name: name, exts: []string{job.ext}})
	}
	sort.Slice(present, func(a, b int) bool { return present[a].name < present[b].name })
	return present
}

// siblingTop is the checkout a resolved scan root belongs to: the resolved
// root itself, or its ancestor that matches ../<name> when the root is a
// folder inside the repository.
func siblingTop(resolved, original, name string) string {
	inner := strings.TrimPrefix(strings.TrimPrefix(original, siblingDirPrefix), name)
	return strings.TrimSuffix(resolved, filepath.FromSlash(inner))
}

// gitOutput runs a local git command in dir and returns its trimmed stdout,
// or an error that carries git's stderr. It stays in featurecheck's process
// group, so a gate stopped by a group signal stops it too.
func gitOutput(dir string, args ...string) (string, error) {
	return runGit(context.Background(), false, dir, args...)
}

// remoteGitOutput is gitOutput for a command that may start ssh (ls-remote):
// it runs in its own process group, killed whole when ctx ends, so ssh cannot
// outlive the deadline or an interrupted gate.
func remoteGitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	return runGit(ctx, true, dir, args...)
}

func runGit(ctx context.Context, ownGroup bool, dir string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "git", args...) // #nosec G204 G702 -- fixed git binary; args are featurecheck's own git subcommands, not user input
	command.Dir = dir
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if ownGroup {
		stopProcessGroup(command)
	}
	// Stop waiting for pipes a lingering child still holds.
	command.WaitDelay = 5 * time.Second
	out, err := command.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("git %s: %w", args[0], ctx.Err())
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// siblingHead is the commit a sibling root is checked out at. The root must
// be the top of its checkout, so a plain directory inside another repository
// is not taken for that repository.
func siblingHead(dir string) (string, error) {
	top, err := gitOutput(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	if !sameDir(top, dir) {
		return "", fmt.Errorf("not the top of a git checkout (that is %s)", top)
	}
	return gitOutput(dir, "rev-parse", "--verify", "HEAD^{commit}")
}

// sameDir compares two paths after making them absolute, since git reports
// the top of a checkout as an absolute path and scan roots are relative.
func sameDir(a, b string) bool {
	return realPath(a) != "" && realPath(a) == realPath(b)
}

func realPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return ""
	}
	return real
}

// dirtyState is git's short status of a checkout, untracked files included,
// since the scan reads them too, plus any ignored file the scan would read as
// a test with one of exts (marked "!!"). Empty means clean. The untracked
// option is explicit, so a status.showUntrackedFiles setting cannot hide them.
// git lists an ignored nested checkout (a worktree under .claude/, say) as its
// folder alone, without the files in it; the scan walks into it, so such a
// folder counts unless the scan skips it.
func dirtyState(dir string, exts []string) (string, error) {
	status, err := gitOutput(dir, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	ignored, err := gitOutput(dir, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	lines := []string{}
	if status != "" {
		lines = append(lines, status)
	}
	for _, path := range strings.Split(ignored, "\x00") {
		if path != "" && (scannedTestSource(path, exts) || scannedNestedCheckout(path)) {
			lines = append(lines, "!! "+path)
		}
	}
	return strings.Join(lines, "\n"), nil
}

// scannedTestSource reports whether scanMarkers would read the file at rel,
// relative to a root, as a test: it has one of the scan jobs' extensions and
// is a test source outside the build and worktree folders the scan skips.
func scannedTestSource(rel string, exts []string) bool {
	if !slices.ContainsFunc(exts, func(ext string) bool { return strings.HasSuffix(rel, ext) }) {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, dir := range parts[:len(parts)-1] {
		if skipDirs[dir] || strings.HasPrefix(dir, ".wt-") {
			return false
		}
	}
	return isTestSource(rel)
}

// scannedNestedCheckout reports whether rel is a folder entry (git's form for
// a nested checkout it does not enter) that scanMarkers would walk into.
func scannedNestedCheckout(rel string) bool {
	if !strings.HasSuffix(rel, "/") {
		return false
	}
	for _, dir := range strings.Split(strings.TrimSuffix(filepath.ToSlash(rel), "/"), "/") {
		if skipDirs[dir] || strings.HasPrefix(dir, ".wt-") {
			return false
		}
	}
	return true
}

// logSiblingRevisions writes the commit each present sibling root credits
// from, so a gate log records which revisions the ratchet read.
func logSiblingRevisions(siblings []sibling, w io.Writer) {
	for _, s := range siblings {
		head, err := siblingHead(s.dir)
		if err != nil {
			fmt.Fprintf(w, "featurecheck: scan root %s has no commit to record: %v\n", s.dir, err)
			continue
		}
		note := ""
		if dirty, err := dirtyState(s.dir, s.exts); err != nil || dirty != "" {
			note = " with uncommitted changes"
		}
		fmt.Fprintf(w, "featurecheck: scan root %s at %s%s\n", s.dir, head, note)
	}
}

// checkVerifiedHeads refuses when a present sibling's commit is not the one
// gate entry verified, or, as gate entry does, when it has uncommitted or
// untracked files outside contains mode. With siblingsVerifiedEnv unset it
// checks nothing.
func checkVerifiedHeads(siblings []sibling, stderr io.Writer) bool {
	value, set := os.LookupEnv(siblingsVerifiedEnv)
	if !set {
		return true
	}
	verified := map[string]string{}
	for _, field := range strings.Fields(value) {
		name, sha, _ := strings.Cut(field, "=")
		verified[name] = sha
	}
	ok := true
	for _, s := range siblings {
		head, err := siblingHead(s.dir)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "featurecheck: %s: cannot read the commit at %s: %v\n", s.name, s.dir, err)
			ok = false
		case verified[s.name] == "":
			fmt.Fprintf(stderr, "featurecheck: %s at %s was not checked at gate entry\n", s.name, s.dir)
			ok = false
		case verified[s.name] != head:
			fmt.Fprintf(stderr, "featurecheck: %s moved from %s to %s since gate entry checked it\n", s.name, verified[s.name], head)
			ok = false
		default:
			dirty, err := dirtyState(s.dir, s.exts)
			switch {
			case err != nil:
				fmt.Fprintf(stderr, "featurecheck: %s: cannot read the status of %s: %v\n", s.name, s.dir, err)
				ok = false
			case dirty != "" && os.Getenv(siblingsMatchEnv) == "contains":
				fmt.Fprintf(stderr, "featurecheck: warning: %s has uncommitted or untracked files, which the scan reads\n", s.dir)
			case dirty != "":
				fmt.Fprintf(stderr, "featurecheck: %s: %s changed since gate entry checked it:\n%s\n", s.name, s.dir, dirty)
				ok = false
			}
		}
	}
	return ok
}

// remoteMain asks a sibling's remote repository for its main commit.
func remoteMain(ctx context.Context, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	out, err := remoteGitOutput(ctx, ".", "ls-remote", "--exit-code", url, "refs/heads/main")
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) != 2 || fields[1] != "refs/heads/main" {
		return "", fmt.Errorf("unexpected ls-remote output %q", out)
	}
	return fields[0], nil
}

// containsCommit reports whether commit is an ancestor of head in dir. A
// commit the checkout has never fetched is not contained.
func containsCommit(dir, commit, head string) bool {
	_, err := gitOutput(dir, "merge-base", "--is-ancestor", commit, head)
	return err == nil
}

// checkSiblingFreshness compares every present sibling root with its main on
// GitHub. It returns 0 when all are fresh, 1 when one is stale and 2 when one
// cannot be checked. On 0 it writes name=sha for each sibling to stdout, the
// value gate entry exports as siblingsVerifiedEnv; its notes go to stderr.
func checkSiblingFreshness(siblings []sibling, stdout, stderr io.Writer) int {
	mode := os.Getenv(siblingsMatchEnv)
	switch mode {
	case "":
		mode = "equal"
	case "equal", "contains":
	default:
		fmt.Fprintf(stderr, "featurecheck: %s=%q: want equal or contains\n", siblingsMatchEnv, mode)
		return 2
	}
	prefix := os.Getenv(siblingsRemoteEnv)
	if prefix == "" {
		prefix = defaultSiblingsRemote
	}
	// ls-remote runs in its own process group (remoteGitOutput), outside the
	// one the gate stops on interruption, so a termination signal cancels it
	// here and featurecheck kills that group before it exits.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	status := 0
	var heads []string
	for _, s := range siblings {
		url := prefix + strings.TrimPrefix(s.name, "beamfall-") + ".git"
		head, err := siblingHead(s.dir)
		if err != nil {
			fmt.Fprintf(stderr, "featurecheck: %s: cannot read the commit at %s: %v\n", s.name, s.dir, err)
			status = max(status, 2)
			continue
		}
		main, err := remoteMain(ctx, url)
		if ctx.Err() != nil {
			fmt.Fprintf(stderr, "featurecheck: interrupted while reading main for %s\n", s.name)
			return 2
		}
		if err != nil {
			fmt.Fprintf(stderr, "featurecheck: %s: cannot read main from %s: %v\n"+
				"  (set %s to a remote prefix this machine can read, such as https://github.com/beamfall/)\n",
				s.name, url, err, siblingsRemoteEnv)
			status = max(status, 2)
			continue
		}
		switch {
		case head == main:
			fmt.Fprintf(stderr, "featurecheck: %s at %s is GitHub main\n", s.name, head)
		case mode == "contains" && containsCommit(s.dir, main, head):
			fmt.Fprintf(stderr, "featurecheck: %s at %s contains GitHub main %s (%s=contains)\n", s.name, head, main, siblingsMatchEnv)
		default:
			relation := "is not"
			if mode == "contains" {
				relation = "does not contain"
			}
			fmt.Fprintf(stderr, "featurecheck: %s: %s at %s %s GitHub main %s\n", s.name, s.dir, head, relation, main)
			status = max(status, 1)
			continue
		}
		// The scan reads the working tree, so uncommitted or untracked files
		// credit cells main does not. A merge-train layout may carry a change
		// under test in a linked worktree, so contains only warns.
		dirty, err := dirtyState(s.dir, s.exts)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "featurecheck: %s: cannot read the status of %s: %v\n", s.name, s.dir, err)
			status = max(status, 2)
		case dirty != "" && mode == "contains":
			fmt.Fprintf(stderr, "featurecheck: warning: %s has uncommitted or untracked files, which the scan reads\n", s.dir)
		case dirty != "":
			fmt.Fprintf(stderr, "featurecheck: %s: %s has uncommitted or untracked files, which the scan would credit:\n%s\n", s.name, s.dir, dirty)
			status = max(status, 1)
		}
		heads = append(heads, s.name+"="+head)
	}
	// A signal during a local git call is caught too; it must not pass.
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "featurecheck: interrupted while checking siblings")
		return 2
	}
	if status == 0 {
		for _, line := range heads {
			fmt.Fprintln(stdout, line)
		}
	}
	if status == 1 {
		fmt.Fprintf(stderr, "featurecheck: stale sibling checkouts credit cells GitHub main does not (CORE-4842).\n"+
			"  Lay siblings out fresh with the workspace's script/fresh-siblings.sh and set %s to that directory;\n"+
			"  for a merge-train layout of main plus PR merges, also set %s=contains.\n", siblingsRootEnv, siblingsMatchEnv)
	}
	return status
}
