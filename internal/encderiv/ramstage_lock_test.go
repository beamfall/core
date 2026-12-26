package encderiv

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ramStageHelperEnv marks the child process, which stages in its working
// directory.
const ramStageHelperEnv = "BEAMFALL_TEST_RAM_STAGE_CHILD"

// TestRAMStageHelperProcess is the other server of
// TestRAMStageSweepSparesARunningServer: it holds a job until it is killed.
func TestRAMStageHelperProcess(t *testing.T) {
	if os.Getenv(ramStageHelperEnv) == "" {
		t.Skip("runs only as a child process")
	}
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	stage, err := NewRAMStage(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	dir, release, err := stage.Acquire(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := os.WriteFile(filepath.Join(dir, "0001"+StageSuffix), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = os.Stdout.WriteString("dir=" + dir + "\n")
	_, _ = os.Stdin.Read(make([]byte, 1)) // until killed, or the parent goes away
}

func TestRAMStageSweepSparesARunningServer(t *testing.T) {
	root := privateTempDir(t)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRAMStageHelperProcess$", "-test.v") // #nosec G204 G702 -- this test binary
	cmd.Dir = root
	cmd.Env = append(os.Environ(), ramStageHelperEnv+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var dir string
	for lines := bufio.NewScanner(stdout); dir == "" && lines.Scan(); {
		if _, after, ok := strings.Cut(lines.Text(), "dir="); ok {
			dir = after
		}
	}
	if dir == "" {
		_ = cmd.Process.Kill()
		t.Fatalf("the other server made no job directory: %v", cmd.Wait())
	}

	stage, err := NewRAMStage(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	sweepErr := stage.Sweep()
	_, statErr := os.Stat(filepath.Join(dir, "0001"+StageSuffix))
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if sweepErr != nil {
		t.Fatal(sweepErr)
	}
	if statErr != nil {
		t.Fatalf("sweep removed a running server's staging file: %v", statErr)
	}

	if err := stage.Sweep(); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("a killed server left %v after a sweep, err %v", entries, err)
	}
}

// TestRAMStageAcquireSurvivesASweepBeforeItsLock: a sweep that takes a new
// lock file before its maker locks it costs the maker a name, not the job.
func TestRAMStageAcquireSurvivesASweepBeforeItsLock(t *testing.T) {
	root := privateTempDir(t)
	stage, err := NewRAMStage(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewRAMStage(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	made := 0
	stage.makeJobHook = func() {
		if made++; made == 1 {
			if err := other.Sweep(); err != nil {
				t.Error(err)
			}
		}
	}
	dir, release, err := stage.Acquire(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("sweep removed an active job directory: %v", err)
	}
	release()
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("release left %v, err %v", entries, err)
	}
}
