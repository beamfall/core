package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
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
	dir  string // the path the scan reads
	name string // the folder name, such as beamfall-web
}

// presentSiblings lists, once each and sorted by name, the sibling roots that
// exist. original holds the jobs before resolveScanJobs, whose ../ prefix
// marks a sibling.
func presentSiblings(original, resolved []scanJob) []sibling {
	seen := map[string]bool{}
	var present []sibling
	for i, job := range resolved {
		if !strings.HasPrefix(original[i].dir, siblingDirPrefix) || seen[job.dir] {
			continue
		}
		seen[job.dir] = true
		if _, err := os.Stat(job.dir); err != nil {
			continue
		}
		present = append(present, sibling{dir: job.dir, name: filepath.Base(original[i].dir)})
	}
	sort.Slice(present, func(a, b int) bool { return present[a].name < present[b].name })
	return present
}

// gitOutput runs git in dir and returns its trimmed stdout, or an error that
// carries git's stderr.
func gitOutput(dir string, args ...string) (string, error) {
	command := exec.Command("git", args...)
	command.Dir = dir
	out, err := command.Output()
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

func sameDir(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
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
		fmt.Fprintf(w, "featurecheck: scan root %s at %s\n", s.dir, head)
	}
}

// remoteMain asks a sibling's remote repository for its main commit.
func remoteMain(url string) (string, error) {
	out, err := gitOutput(".", "ls-remote", "--exit-code", url, "refs/heads/main")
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
// cannot be checked.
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
	status := 0
	for _, s := range siblings {
		url := prefix + strings.TrimPrefix(s.name, "beamfall-") + ".git"
		head, err := siblingHead(s.dir)
		if err != nil {
			fmt.Fprintf(stderr, "featurecheck: %s: cannot read the commit at %s: %v\n", s.name, s.dir, err)
			status = max(status, 2)
			continue
		}
		main, err := remoteMain(url)
		if err != nil {
			fmt.Fprintf(stderr, "featurecheck: %s: cannot read main from %s: %v\n", s.name, url, err)
			status = max(status, 2)
			continue
		}
		switch {
		case head == main:
			fmt.Fprintf(stdout, "featurecheck: %s at %s is GitHub main\n", s.name, head)
		case mode == "contains" && containsCommit(s.dir, main, head):
			fmt.Fprintf(stdout, "featurecheck: %s at %s contains GitHub main %s\n", s.name, head, main)
		default:
			relation := "is not"
			if mode == "contains" {
				relation = "does not contain"
			}
			fmt.Fprintf(stderr, "featurecheck: %s: %s at %s %s GitHub main %s\n", s.name, s.dir, head, relation, main)
			status = max(status, 1)
			continue
		}
		if dirty, err := gitOutput(s.dir, "status", "--porcelain", "--untracked-files=no"); err == nil && dirty != "" {
			fmt.Fprintf(stderr, "featurecheck: warning: %s has uncommitted changes to tracked files, which the scan reads\n", s.dir)
		}
	}
	if status == 1 {
		fmt.Fprintf(stderr, "featurecheck: stale sibling checkouts credit cells GitHub main does not (CORE-4842).\n"+
			"  Lay siblings out fresh with the workspace's script/fresh-siblings.sh and set %s to that directory;\n"+
			"  for a merge-train layout of main plus PR merges, also set %s=contains.\n", siblingsRootEnv, siblingsMatchEnv)
	}
	return status
}
