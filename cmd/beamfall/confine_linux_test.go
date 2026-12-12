//go:build linux

package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/beamfall/core/internal/integrationhost"
)

func TestLandlockRuntimeDoesNotGrantEtcTree(t *testing.T) {
	if slices.Contains(runtimePaths("/usr/bin/ffmpeg"), "/etc") {
		t.Fatal("runtime grants expose the whole /etc tree")
	}
}

func TestLandlockRulesetAttrV049ABIAndPolicy(t *testing.T) {
	const handled = uint64(0x5a5a)
	attr := landlockFilesystemRulesetAttr(handled)
	if attr.Handled_access_fs != handled {
		t.Fatalf("handled filesystem mask = %#x, want %#x", attr.Handled_access_fs, handled)
	}
	if attr.Handled_access_net != 0 || attr.Scoped != 0 || attr.Quiet_access_fs != 0 || attr.Quiet_access_net != 0 || attr.Quiet_scoped != 0 {
		t.Fatalf("non-filesystem Landlock policy unexpectedly populated: %+v", attr)
	}
	if got := unsafe.Offsetof(attr.Handled_access_fs); got != 0 {
		t.Fatalf("handled filesystem mask offset = %d, want kernel ABI offset 0", got)
	}
	if got := unsafe.Sizeof(attr); got != 48 {
		t.Fatalf("Landlock ruleset attribute size = %d, want x/sys v0.49 ABI size 48", got)
	}
}

// unlistedEtcFixture returns a readable regular file directly in /etc that no
// profile lists, or "" when the host has none. A symlink is not a fixture:
// /etc/os-release often points into /usr/lib, which the profiles grant, so
// reading it proves nothing about /etc.
func unlistedEtcFixture() string {
	for _, path := range []string{"/etc/hostname", "/etc/passwd", "/etc/group", "/etc/os-release"} {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if _, err := os.ReadFile(path); err == nil { // #nosec G304 -- path comes from the fixed /etc fixture list above
			return path
		}
	}
	return ""
}

func TestLandlockDeniesUnlistedEtcFileAndAllowsInput(t *testing.T) {
	if os.Getenv("BEAMFALL_LANDLOCK_HELPER") == "1" {
		// Landlock binds the calling thread; probe from the confined one.
		runtime.LockOSThread()
		path := os.Getenv("BEAMFALL_LANDLOCK_PATH")
		ro := []string(nil)
		if os.Getenv("BEAMFALL_LANDLOCK_ALLOW") == "1" {
			ro = []string{os.Getenv("BEAMFALL_LANDLOCK_GRANT")}
		}
		if err := applyConfinement(ro, nil, os.Args[0], gpuGrant{}); err != nil {
			os.Exit(3)
		}
		_, err := os.ReadFile(path)
		if os.Getenv("BEAMFALL_LANDLOCK_ALLOW") == "1" && err == nil {
			os.Exit(0)
		}
		if os.Getenv("BEAMFALL_LANDLOCK_ALLOW") != "1" && errors.Is(err, os.ErrPermission) {
			os.Exit(0)
		}
		os.Exit(4)
	}
	if landlockABI() < 1 {
		t.Skip("Landlock is unavailable on this kernel")
	}
	denied := unlistedEtcFixture()
	if denied == "" {
		t.Skip("no stable readable /etc fixture")
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestLandlockDeniesUnlistedEtcFileAndAllowsInput")
	cmd.Env = append(os.Environ(), "BEAMFALL_LANDLOCK_HELPER=1", "BEAMFALL_LANDLOCK_PATH="+denied)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("unlisted /etc read was not denied: %v %s", err, out)
	}

	inputDir := t.TempDir()
	input := inputDir + "/input"
	if err := os.WriteFile(input, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(os.Args[0], "-test.run=TestLandlockDeniesUnlistedEtcFileAndAllowsInput")
	cmd.Env = append(os.Environ(), "BEAMFALL_LANDLOCK_HELPER=1", "BEAMFALL_LANDLOCK_ALLOW=1", "BEAMFALL_LANDLOCK_GRANT="+inputDir, "BEAMFALL_LANDLOCK_PATH="+input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("declared read path was denied: %v %s", err, out)
	}
}

func TestLandlockDevNullUsesFileValidAccess(t *testing.T) {
	abi := landlockABI()
	if abi < 1 {
		t.Skip("Landlock is unavailable on this kernel")
	}

	attr := landlockFilesystemRulesetAttr(handledAccess(abi))
	rulesetFD, err := landlockCreateRuleset(&attr)
	if err != nil {
		t.Fatalf("landlockCreateRuleset: %v", err)
	}
	defer unix.Close(rulesetFD)

	if err := addPathBeneath(rulesetFD, "/dev/null", nullDeviceAccess()); err != nil {
		t.Fatalf("file-valid /dev/null access rejected: %v", err)
	}

	directoryAccess := readAccess() | writeAccessFor(abi)
	if err := addPathBeneath(rulesetFD, "/dev/null", directoryAccess); !errors.Is(err, unix.EINVAL) {
		t.Fatalf("directory access on /dev/null error = %v, want EINVAL", err)
	}
}

// TestLocalInferenceConfinementFailsClosedWithoutLandlock is the audit finding
// itself: where the ffmpeg profile treats a kernel without landlock as "rlimits
// carry the weight", local inference must refuse the launch.
func TestLocalInferenceConfinementFailsClosedWithoutLandlock(t *testing.T) {
	original := localInferenceLandlockABI
	t.Cleanup(func() { localInferenceLandlockABI = original })
	localInferenceLandlockABI = func() int { return -1 }

	err := applyLocalInferenceConfinement([]string{"/tmp"}, []string{"/tmp"}, os.Args[0])
	if !errors.Is(err, integrationhost.ErrLocalInferenceConfinementUnavailable) {
		t.Fatalf("error = %v, want ErrLocalInferenceConfinementUnavailable", err)
	}
	if onThrowawayThread(func() error { return applyConfinement([]string{"/tmp"}, nil, os.Args[0], gpuGrant{}) }) != nil {
		t.Fatal("the ffmpeg profile must keep its own best-effort posture")
	}
}

// onThrowawayThread runs f, which may really confine its calling thread, on a
// goroutine locked to its own OS thread and never unlocked, so the runtime
// retires that thread when the goroutine exits. Confining a test goroutine's
// thread directly would leave it confined and silently deny later tests that
// the scheduler places on it.
func onThrowawayThread(f func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		done <- f()
	}()
	return <-done
}

// TestLocalInferenceConfinementRefusesKernelsWithoutTruncateFence covers the
// half of the fail-closed contract a landlock-capable kernel can still miss:
// ABI 1 and 2 create a ruleset happily, but LANDLOCK_ACCESS_FS_TRUNCATE does
// not exist until ABI 3, so the read-only model and input roots would remain
// emptiable through truncate(2). That is refused like no landlock at all.
func TestLocalInferenceConfinementRefusesKernelsWithoutTruncateFence(t *testing.T) {
	original := localInferenceLandlockABI
	t.Cleanup(func() { localInferenceLandlockABI = original })

	for _, abi := range []int{1, integrationhost.LocalInferenceMinLandlockABI - 1} {
		localInferenceLandlockABI = func() int { return abi }
		err := applyLocalInferenceConfinement([]string{"/tmp"}, []string{"/tmp"}, os.Args[0])
		if !errors.Is(err, integrationhost.ErrLocalInferenceConfinementUnavailable) {
			t.Fatalf("landlock ABI %d error = %v, want ErrLocalInferenceConfinementUnavailable", abi, err)
		}
	}
}

// TestLocalInferenceConfinementDeniesHostTrees runs the real ruleset in a
// helper process: the three declared roots behave as declared, and host
// configuration outside them is denied by the kernel.
func TestLocalInferenceConfinementDeniesHostTrees(t *testing.T) {
	if os.Getenv("BEAMFALL_LOCAL_INFERENCE_HELPER") == "1" {
		localInferenceConfinementHelper()
		return
	}
	if !integrationhost.LocalInferenceLandlockEnforceable(landlockABI()) {
		t.Skipf("kernel landlock ABI %d is below the local inference floor %d",
			landlockABI(), integrationhost.LocalInferenceMinLandlockABI)
	}
	denied := unlistedEtcFixture()
	if denied == "" {
		t.Skip("no stable readable /etc fixture")
	}
	input, model, work := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(input, "media.bin"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, probe := range []string{"read-input", "write-work", "read-etc", "write-model"} {
		cmd := exec.Command(os.Args[0], "-test.run=TestLocalInferenceConfinementDeniesHostTrees")
		cmd.Env = append(os.Environ(),
			"BEAMFALL_LOCAL_INFERENCE_HELPER=1",
			"BEAMFALL_LOCAL_INFERENCE_PROBE="+probe,
			"BEAMFALL_LOCAL_INFERENCE_INPUT="+input,
			"BEAMFALL_LOCAL_INFERENCE_MODEL="+model,
			"BEAMFALL_LOCAL_INFERENCE_WORK="+work,
			"BEAMFALL_LOCAL_INFERENCE_ETC="+denied,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("probe %s did not behave as declared: %v\n%s", probe, err, out)
		}
	}
}

// localInferenceConfinementHelper applies the real profile to itself and exits
// 0 only when the probe's declared outcome holds.
func localInferenceConfinementHelper() {
	// Landlock binds the calling thread; probe from the confined one.
	runtime.LockOSThread()
	input := os.Getenv("BEAMFALL_LOCAL_INFERENCE_INPUT")
	model := os.Getenv("BEAMFALL_LOCAL_INFERENCE_MODEL")
	work := os.Getenv("BEAMFALL_LOCAL_INFERENCE_WORK")
	if err := applyLocalInferenceConfinement([]string{input, model}, []string{work}, os.Args[0]); err != nil {
		os.Exit(3)
	}
	var err error
	switch os.Getenv("BEAMFALL_LOCAL_INFERENCE_PROBE") {
	case "read-input":
		_, err = os.ReadFile(filepath.Join(input, "media.bin"))
	case "write-work":
		err = os.WriteFile(filepath.Join(work, "labels.json"), []byte("{}"), 0o600)
	case "read-etc":
		if _, readErr := os.ReadFile(os.Getenv("BEAMFALL_LOCAL_INFERENCE_ETC")); errors.Is(readErr, os.ErrPermission) { // #nosec G703 -- the parent test sets this path; reading outside the grants is the probe and must be denied
			os.Exit(0)
		}
		os.Exit(4)
	case "write-model":
		if writeErr := os.WriteFile(filepath.Join(model, "escape"), []byte("no"), 0o600); errors.Is(writeErr, os.ErrPermission) {
			os.Exit(0)
		}
		os.Exit(4)
	default:
		os.Exit(5)
	}
	if err != nil {
		os.Exit(4)
	}
	os.Exit(0)
}

// TestNoNetworkFilterChecksArchitectureBeforeSyscallNumber pins the ordering a
// syscall-number filter depends on: the architecture word is validated first,
// so a foreign personality cannot reach the number comparisons at all.
func TestNoNetworkFilterChecksArchitectureBeforeSyscallNumber(t *testing.T) {
	arch, ok := seccompNativeArch[runtime.GOARCH]
	if !ok {
		t.Fatalf("no seccomp architecture token for linux/%s", runtime.GOARCH)
	}
	filter := noNetworkFilter(arch)
	const denyErrno = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
	if filter[0].Code != unix.BPF_LD|unix.BPF_W|unix.BPF_ABS || filter[0].K != 4 {
		t.Fatalf("first instruction = %+v, want a load of the architecture word", filter[0])
	}
	if filter[1].K != arch || filter[1].Jt != 1 {
		t.Fatalf("second instruction = %+v, want an equality test against %#x", filter[1], arch)
	}
	if filter[2].Code != unix.BPF_RET|unix.BPF_K || filter[2].K != denyErrno {
		t.Fatalf("foreign architecture instruction = %+v, want a deny return", filter[2])
	}
	if filter[3].K != 0 {
		t.Fatalf("fourth instruction = %+v, want a load of the syscall number", filter[3])
	}
	if filter[len(filter)-1].K != unix.SECCOMP_RET_ALLOW {
		t.Fatalf("last instruction = %+v, want the allow return", filter[len(filter)-1])
	}
}

// confineShimHelperEnv selects the shim role of
// TestShimExecsConfinedWorkerWhenThreadsMigrate: the helper process runs the
// real shim entry point and execs this test binary as the worker probe.
const confineShimHelperEnv = "BEAMFALL_CONFINE_SHIM_HELPER"

// confinedWorkerProbeArg is the positional argument that marks the exec'd
// worker role. It travels in argv rather than the environment because the
// local inference shim execs its target with an empty environment.
const confinedWorkerProbeArg = "beamfall-confined-worker-probe"

// TestShimExecsConfinedWorkerWhenThreadsMigrate proves the worker a shim execs
// is confined even when the Go scheduler moves the shim's goroutine to another
// OS thread between confinement and exec. no_new_privs, seccomp and landlock
// bind the calling thread only, and execve from any thread replaces the whole
// process with that thread's credentials, so an unlocked goroutine that
// migrated would exec an unconfined worker. Before the real exec the helper
// calls moveOffThread, which deterministically moves an unlocked goroutine to
// another thread, and fails if the goroutine left the thread it confined.
func TestShimExecsConfinedWorkerWhenThreadsMigrate(t *testing.T) {
	if mode := os.Getenv(confineShimHelperEnv); mode != "" {
		confineShimHelper(mode)
		return
	}
	abi := landlockABI()
	if abi < 1 {
		t.Skip("Landlock is unavailable on this kernel")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	for _, mode := range []string{"ffmpeg", "local-inference"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "local-inference" && !integrationhost.LocalInferenceLandlockEnforceable(abi) {
				t.Skipf("kernel landlock ABI %d is below the local inference floor %d",
					abi, integrationhost.LocalInferenceMinLandlockABI)
			}
			outside := t.TempDir()
			denied := filepath.Join(outside, "denied")
			if err := os.WriteFile(denied, []byte("secret"), 0o600); err != nil {
				t.Fatal(err)
			}
			input, model, work := t.TempDir(), t.TempDir(), t.TempDir()
			if err := os.Chmod(model, 0o700); err != nil { // #nosec G302 -- model is a directory; owner-only 0700 is the least that keeps it traversable
				t.Fatal(err)
			}
			cmd := exec.Command(self, "-test.run=^TestShimExecsConfinedWorkerWhenThreadsMigrate$")
			cmd.Env = append(os.Environ(),
				confineShimHelperEnv+"="+mode,
				"BEAMFALL_CONFINE_SHIM_DENIED="+denied,
				"BEAMFALL_CONFINE_SHIM_INPUT="+input,
				"BEAMFALL_CONFINE_SHIM_MODEL="+model,
				"BEAMFALL_CONFINE_SHIM_WORK="+work,
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("exec'd worker was not confined: %v\n%s", err, out)
			}
			t.Logf("%s", out)
		})
	}
}

// confineShimHelper runs one shim exactly as production does, except that the
// exec is preceded by moveOffThread, and a goroutine that moved exits non-zero.
func confineShimHelper(mode string) {
	self, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	denied := os.Getenv("BEAMFALL_CONFINE_SHIM_DENIED")
	probe := []string{self, "-test.run=^TestConfinedWorkerProbe$", confinedWorkerProbeArg, mode, denied}
	original := execShimTarget
	execShimTarget = func(path string, argv, env []string) error {
		if before, after, _ := moveOffThread(); after != before {
			fmt.Fprintf(os.Stderr, "shim goroutine moved from OS thread %d to %d before exec: not locked to its confined thread\n", before, after)
			os.Exit(5)
		}
		return original(path, argv, env)
	}
	switch mode {
	case "ffmpeg":
		err = runFFmpegShim(ffmpegShimRequest{argv: probe})
	case "local-inference":
		err = runLocalInferenceShim(
			os.Getenv("BEAMFALL_CONFINE_SHIM_INPUT"),
			os.Getenv("BEAMFALL_CONFINE_SHIM_MODEL"),
			os.Getenv("BEAMFALL_CONFINE_SHIM_WORK"),
			probe)
	default:
		err = fmt.Errorf("unknown shim mode %q", mode)
	}
	fmt.Fprintf(os.Stderr, "shim returned without exec: %v\n", err)
	os.Exit(3)
}

// moveOffThread parks the calling goroutine, with a single P, while a second
// goroutine takes over the OS thread it parked on and locks that thread to
// itself. An unlocked caller therefore resumes on a different thread; a caller
// locked to its thread is handed back to that thread. It returns the thread ids
// before and after, and a release func that ends the second goroutine (its
// locked thread exits with it).
func moveOffThread() (before, after int, release func()) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	before = unix.Gettid()
	woke, done := make(chan struct{}), make(chan struct{})
	go func() {
		runtime.LockOSThread()
		close(woke)
		<-done
	}()
	<-woke
	return before, unix.Gettid(), func() { close(done) }
}

// TestShimThreadMoveControl proves moveOffThread moves an unlocked goroutine
// and keeps a locked one, so TestShimExecsConfinedWorkerWhenThreadsMigrate
// fails when a shim stops calling lockShimThread instead of passing by chance.
func TestShimThreadMoveControl(t *testing.T) {
	for _, locked := range []bool{false, true} {
		got := make(chan [2]int)
		go func() {
			if locked {
				runtime.LockOSThread() // never unlocked: the thread exits with this goroutine
			}
			before, after, release := moveOffThread()
			release()
			got <- [2]int{before, after}
		}()
		tids := <-got
		if moved := tids[0] != tids[1]; moved == locked {
			t.Errorf("locked=%v: goroutine went from thread %d to %d, moved=%v, want %v",
				locked, tids[0], tids[1], moved, !locked)
		}
	}
}

// TestConfinedWorkerProbe is the exec'd worker. It only does anything when a
// shim helper launched it; it then checks, from inside the new process image,
// every half of the profile its shim promised and exits non-zero on the first
// gap. It reports through the exit status because the landlock domain denies
// the filesystem writes the testing framework could otherwise need.
func TestConfinedWorkerProbe(t *testing.T) {
	args := flag.Args()
	if len(args) != 3 || args[0] != confinedWorkerProbeArg {
		t.Skip("runs only as the worker a shim helper execs")
	}
	mode, denied := args[1], args[2]
	var gaps []string
	if nnp, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0); err != nil || nnp != 1 {
		gaps = append(gaps, fmt.Sprintf("no_new_privs = %d (%v), want 1", nnp, err))
	}
	if _, err := os.ReadFile(denied); !errors.Is(err, os.ErrPermission) { // #nosec G304 -- the shim helper passes a test-owned path; reading it is the probe and must be denied
		gaps = append(gaps, fmt.Sprintf("read outside the landlock grants: err = %v, want permission denied", err))
	}
	if mode == "local-inference" {
		if sc, err := unix.PrctlRetInt(unix.PR_GET_SECCOMP, 0, 0, 0, 0); err != nil || sc != unix.SECCOMP_MODE_FILTER {
			gaps = append(gaps, fmt.Sprintf("seccomp mode = %d (%v), want filter", sc, err))
		}
		fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
		if err == nil {
			_ = unix.Close(fd)
		}
		if !errors.Is(err, unix.EPERM) {
			gaps = append(gaps, fmt.Sprintf("socket(2) err = %v, want EPERM", err))
		}
	}
	if len(gaps) > 0 {
		fmt.Fprintf(os.Stderr, "%s worker is not confined: %s\n", mode, strings.Join(gaps, "; "))
		os.Exit(4)
	}
	fmt.Fprintf(os.Stderr, "%s worker is confined\n", mode)
	os.Exit(0)
}

// TestRequiredFFmpegConfinementRefusesWithoutLandlock proves --require-landlock
// fails closed on a kernel without landlock while the default best-effort path
// still runs on rlimits alone.
func TestRequiredFFmpegConfinementRefusesWithoutLandlock(t *testing.T) {
	original := ffmpegLandlockABI
	t.Cleanup(func() { ffmpegLandlockABI = original })
	ffmpegLandlockABI = func() int { return 0 }
	if err := applyRequiredConfinement(nil, nil, "/usr/bin/ffmpeg", gpuGrant{}); !errors.Is(err, errLandlockRequired) {
		t.Fatalf("applyRequiredConfinement without landlock = %v, want errLandlockRequired", err)
	}
	if err := applyConfinement(nil, nil, "/usr/bin/ffmpeg", gpuGrant{}); err != nil {
		t.Fatalf("best-effort applyConfinement without landlock = %v, want nil", err)
	}
}

// TestRequiredFFmpegConfinementRefusesLandlockWithoutTruncate proves
// --require-landlock refuses landlock ABI 1 and 2, whose rulesets cannot handle
// truncate(2), before building any ruleset, and that the ABI it accepts puts
// the truncate right in the handled set, where no rule grants it.
func TestRequiredFFmpegConfinementRefusesLandlockWithoutTruncate(t *testing.T) {
	original := ffmpegLandlockABI
	t.Cleanup(func() { ffmpegLandlockABI = original })
	for _, abi := range []int{1, 2} {
		ffmpegLandlockABI = func() int { return abi }
		err := applyRequiredConfinement(nil, nil, "/usr/bin/ffmpeg", gpuGrant{})
		if !errors.Is(err, errLandlockRequired) || !strings.Contains(err.Error(), "truncate") {
			t.Fatalf("applyRequiredConfinement on landlock ABI %d = %v, want an errLandlockRequired naming truncate", abi, err)
		}
	}
	if handledAccess(requiredLandlockMinABI)&unix.LANDLOCK_ACCESS_FS_TRUNCATE == 0 {
		t.Fatalf("handledAccess(%d) leaves truncate unhandled", requiredLandlockMinABI)
	}
	if writeAccessFor(requiredLandlockMinABI)&unix.LANDLOCK_ACCESS_FS_TRUNCATE == 0 {
		t.Fatalf("writeAccessFor(%d) cannot grant truncate on a read-write path", requiredLandlockMinABI)
	}
	if readAccess()&unix.LANDLOCK_ACCESS_FS_TRUNCATE != 0 {
		t.Fatal("readAccess grants truncate on a read-only path")
	}
}

// driFixture points the GPU grant paths at a temporary tree for one test: two
// render nodes, a primary node and an OpenCL registry, all regular files so no
// privilege is needed to make them.
func driFixture(t *testing.T) (dri, vendors string) {
	t.Helper()
	root := t.TempDir()
	dri = filepath.Join(root, "dri")
	vendors = filepath.Join(root, "OpenCL", "vendors")
	for _, dir := range []string{dri, vendors} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{
		filepath.Join(dri, "renderD128"), filepath.Join(dri, "renderD129"),
		filepath.Join(dri, "card0"), filepath.Join(vendors, "intel.icd"),
	} {
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sysfs := filepath.Join(root, "sys", "renderD128")
	if err := os.MkdirAll(sysfs, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sysfs, "vendor"), []byte("0x8086\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setDRIPaths(t, dri, vendors)
	return dri, vendors
}

func setDRIPaths(t *testing.T, dri, vendors string) {
	t.Helper()
	oldDRI, oldVendors, oldSysfs := driDir, openCLVendorsDir, renderNodeSysfsDevice
	t.Cleanup(func() { driDir, openCLVendorsDir, renderNodeSysfsDevice = oldDRI, oldVendors, oldSysfs })
	driDir, openCLVendorsDir = dri, vendors
	// Fixture render nodes are regular files with no sysfs device; map each to
	// <fixture root>/sys/<node name> when the fixture made that directory. It
	// sits outside the DRI directory so the renderD* glob never matches it.
	renderNodeSysfsDevice = func(node string) (string, bool) {
		dev := filepath.Join(filepath.Dir(dri), "sys", filepath.Base(node))
		if info, err := os.Stat(dev); err == nil && info.IsDir() { // #nosec G703 -- fixture path beneath a temporary directory
			return dev, true
		}
		return "", false
	}
}

// TestFFmpegRulesGrantGPUPathsOnlyWithDRI pins the CORE-2158 ruleset: without
// --dri nothing under the DRI or OpenCL trees is granted; with it, the DRI
// directory is listable only, each render node gets file-valid read/write
// (plus device ioctl from ABI 5), no primary node is granted, and the OpenCL
// registry is read-only.
func TestFFmpegRulesGrantGPUPathsOnlyWithDRI(t *testing.T) {
	dri, vendors := driFixture(t)
	gpu := func(rules []landlockRule) map[string]landlockRule {
		out := map[string]landlockRule{}
		for _, rule := range rules {
			if strings.HasPrefix(rule.path, filepath.Dir(dri)) {
				out[rule.path] = rule
			}
		}
		return out
	}
	if got := gpu(ffmpegRules([]string{"/media"}, []string{"/out"}, "/usr/bin/ffmpeg", 5, gpuGrant{})); len(got) != 0 {
		t.Fatalf("ruleset without --dri grants GPU paths: %v", got)
	}
	sysfsDir := filepath.Join(filepath.Dir(dri), "sys", "renderD128")
	for _, abi := range []int{1, 3, 4, 5, 6} {
		got := gpu(ffmpegRules(nil, nil, "/usr/bin/ffmpeg", abi, gpuGrant{dri: true}))
		fileRW := uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE)
		if abi >= 5 {
			fileRW |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
		}
		want := map[string]landlockRule{
			dri:                              {path: dri, access: unix.LANDLOCK_ACCESS_FS_READ_DIR, optional: true},
			filepath.Join(dri, "renderD128"): {path: filepath.Join(dri, "renderD128"), access: fileRW, optional: true},
			filepath.Join(dri, "renderD129"): {path: filepath.Join(dri, "renderD129"), access: fileRW, optional: true},
			// renderD128's own sysfs device directory, read-only; renderD129
			// has none in the fixture and gets no sysfs rule.
			sysfsDir: {path: sysfsDir, access: readAccess(), optional: true},
			vendors:  {path: vendors, access: readAccess(), optional: true},
		}
		if !maps.Equal(got, want) {
			t.Errorf("ABI %d GPU rules = %+v, want %+v", abi, got, want)
		}
	}
}

// TestFFmpegRulesDRIOnMissingPathsGrantsNothing proves a host without a GPU or
// an ICD registry gets no render-node rule, and that every GPU rule is
// optional, so its absence never fails the job's confinement.
func TestFFmpegRulesDRIOnMissingPathsGrantsNothing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")
	setDRIPaths(t, filepath.Join(missing, "dri"), filepath.Join(missing, "vendors"))
	for _, rule := range hardwareDeviceRules(5) {
		if !rule.optional {
			t.Errorf("GPU rule %q is mandatory", rule.path)
		}
		if strings.Contains(rule.path, "renderD") {
			t.Errorf("render node %q granted on a host without one", rule.path)
		}
	}
}

// TestHardwareDeviceRulesAreLandlockValid installs the GPU rules into a real
// ruleset. A render node is a character device, which rejects directory
// rights with EINVAL; /dev/null stands in for one.
func TestHardwareDeviceRulesAreLandlockValid(t *testing.T) {
	abi := landlockABI()
	if abi < 1 {
		t.Skip("Landlock is unavailable on this kernel")
	}
	dri, vendors := driFixture(t)
	node := filepath.Join(dri, "renderD128")
	if err := os.Remove(node); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/null", node); err != nil {
		t.Fatal(err)
	}
	setDRIPaths(t, dri, vendors)

	attr := landlockFilesystemRulesetAttr(handledAccess(abi))
	rulesetFD, err := landlockCreateRuleset(&attr)
	if err != nil {
		t.Fatalf("landlockCreateRuleset: %v", err)
	}
	defer unix.Close(rulesetFD)
	for _, rule := range hardwareDeviceRules(abi) {
		if err := addPathBeneath(rulesetFD, rule.path, rule.access); err != nil {
			t.Errorf("rule %q (access %#x) rejected: %v", rule.path, rule.access, err)
		}
	}
}

// TestLandlockDRIGrantEnforced runs the confinement for real in a child: with
// --dri a render node opens read-write and the registry reads, the primary node
// stays denied, and without --dri the render node is denied too.
func TestLandlockDRIGrantEnforced(t *testing.T) {
	if os.Getenv("BEAMFALL_LANDLOCK_DRI_HELPER") == "1" {
		runtime.LockOSThread()
		setDRIPaths(t, os.Getenv("BEAMFALL_LANDLOCK_DRI_DIR"), os.Getenv("BEAMFALL_LANDLOCK_DRI_VENDORS"))
		withDRI := os.Getenv("BEAMFALL_LANDLOCK_DRI") == "1"
		if err := applyConfinement(nil, nil, os.Args[0], gpuGrant{dri: withDRI}); err != nil {
			os.Exit(3)
		}
		openErr := func(path string, flag int) error {
			f, err := os.OpenFile(path, flag, 0) // #nosec G304 -- fixture paths beneath a temporary directory
			if err == nil {
				_ = f.Close()
			}
			return err
		}
		render := openErr(filepath.Join(driDir, "renderD128"), os.O_RDWR)
		icd := openErr(filepath.Join(openCLVendorsDir, "intel.icd"), os.O_RDONLY)
		icdWrite := openErr(filepath.Join(openCLVendorsDir, "intel.icd"), os.O_WRONLY)
		card := openErr(filepath.Join(driDir, "card0"), os.O_RDONLY)
		sysfsVendor := filepath.Join(filepath.Dir(driDir), "sys", "renderD128", "vendor")
		vendor := openErr(sysfsVendor, os.O_RDONLY)
		vendorWrite := openErr(sysfsVendor, os.O_WRONLY)
		if !errors.Is(card, os.ErrPermission) || !errors.Is(icdWrite, os.ErrPermission) ||
			!errors.Is(vendorWrite, os.ErrPermission) {
			os.Exit(4)
		}
		if withDRI && (render != nil || icd != nil || vendor != nil) {
			os.Exit(5)
		}
		if !withDRI && (!errors.Is(render, os.ErrPermission) || !errors.Is(icd, os.ErrPermission) ||
			!errors.Is(vendor, os.ErrPermission)) {
			os.Exit(6)
		}
		os.Exit(0)
	}
	if landlockABI() < 1 {
		t.Skip("Landlock is unavailable on this kernel")
	}
	dri, vendors := driFixture(t)
	for _, withDRI := range []string{"1", "0"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLandlockDRIGrantEnforced$") // #nosec G204 G702 -- re-execs this test binary
		cmd.Env = append(os.Environ(), "BEAMFALL_LANDLOCK_DRI_HELPER=1", "BEAMFALL_LANDLOCK_DRI="+withDRI,
			"BEAMFALL_LANDLOCK_DRI_DIR="+dri, "BEAMFALL_LANDLOCK_DRI_VENDORS="+vendors)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("--dri=%s child: %v %s", withDRI, err, out)
		}
	}
}

// nvidiaFixture points the NVIDIA grant paths at a temporary tree for one
// test: the device nodes an NVIDIA host carries (as regular files, so no
// privilege is needed), the driver's procfs directory listing three GPUs, and
// a sysfs tree in which the first GPU's bus ID links to its PCI device
// directory, the second has no link and the third links outside /sys/devices.
func nvidiaFixture(t *testing.T) (root string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dev := filepath.Join(root, "dev")
	proc := filepath.Join(root, "proc", "driver", "nvidia")
	sys := filepath.Join(root, "sys")
	files := []string{
		filepath.Join(dev, "nvidiactl"), filepath.Join(dev, "nvidia-uvm"), filepath.Join(dev, "nvidia-uvm-tools"),
		filepath.Join(dev, "nvidia-modeset"), filepath.Join(dev, "nvidia0"), filepath.Join(dev, "nvidia1"),
		filepath.Join(dev, "nvidia1a"), filepath.Join(dev, "nvidia-caps", "nvidia-cap1"), filepath.Join(dev, "sda"),
		filepath.Join(proc, "params"),
		filepath.Join(proc, "gpus", "0000:01:00.0", "information"),
		filepath.Join(proc, "gpus", "0000:02:00.0", "information"),
		filepath.Join(proc, "gpus", "0000:03:00.0", "information"),
		filepath.Join(sys, "devices", "pci0000:00", "0000:01:00.0", "numa_node"),
		filepath.Join(sys, "devices", "pci0000:00", "0000:00:02.0", "vendor"),
		filepath.Join(root, "outside", "secret"),
	}
	for _, file := range files {
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pci := filepath.Join(sys, "bus", "pci", "devices")
	if err := os.MkdirAll(pci, 0o750); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"0000:01:00.0": "../../../devices/pci0000:00/0000:01:00.0",
		"0000:03:00.0": filepath.Join(root, "outside"),
	} {
		if err := os.Symlink(target, filepath.Join(pci, link)); err != nil {
			t.Fatal(err)
		}
	}
	setNVIDIAPaths(t, root)
	return root
}

func setNVIDIAPaths(t *testing.T, root string) {
	t.Helper()
	oldDev, oldProc, oldSys := nvidiaDevDir, nvidiaProcDir, sysfsDir
	oldCache, oldLibDirs := ldSoCachePath, nvidiaDriverLibDirs
	t.Cleanup(func() {
		nvidiaDevDir, nvidiaProcDir, sysfsDir = oldDev, oldProc, oldSys
		ldSoCachePath, nvidiaDriverLibDirs = oldCache, oldLibDirs
	})
	nvidiaDevDir = filepath.Join(root, "dev")
	nvidiaProcDir = filepath.Join(root, "proc", "driver", "nvidia")
	sysfsDir = filepath.Join(root, "sys")
	ldSoCachePath = filepath.Join(root, "etc", "ld.so.cache")
	nvidiaDriverLibDirs = []string{filepath.Join(root, "run", "opengl-driver", "lib")}
}

// fakeELF writes a header-only ELF object at path with this process's class
// and, unless machine is non-zero, its machine.
func fakeELF(t *testing.T, path string, machine elf.Machine) {
	t.Helper()
	self, err := os.ReadFile(selfExecutable)
	if err != nil || len(self) < 64 || self[elf.EI_CLASS] != byte(elf.ELFCLASS64) {
		t.Skip("needs a 64-bit ELF test binary")
	}
	header := slices.Clone(self[:64])
	clear(header[32:48]) // e_phoff, e_shoff
	clear(header[56:64]) // e_phnum, e_shentsize, e_shnum, e_shstrndx
	if machine != 0 {
		binary.NativeEndian.PutUint16(header[18:20], uint16(machine))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, header, 0o600); err != nil { // #nosec G703 -- fixture path beneath a temporary directory
		t.Fatal(err)
	}
}

// ldCacheFixture builds a new-format ld.so.cache mapping each key to its value,
// behind an old-format header when old is set.
func ldCacheFixture(old bool, entries [][2]string) []byte {
	var strtab []byte
	base := ldCacheNewHeaderSize + len(entries)*ldCacheNewEntrySize
	offsets := make([][2]uint32, len(entries))
	for i, e := range entries {
		for j, s := range e {
			offsets[i][j] = uint32(base + len(strtab)) // #nosec G115 -- a fixture of a few hundred bytes
			strtab = append(append(strtab, s...), 0)
		}
	}
	data := make([]byte, base)
	copy(data, ldCacheNewMagic)
	binary.NativeEndian.PutUint32(data[20:], uint32(len(entries))) // #nosec G115 -- a handful of fixture entries
	binary.NativeEndian.PutUint32(data[24:], uint32(len(strtab)))  // #nosec G115 -- a fixture of a few hundred bytes
	for i := range entries {
		entry := data[ldCacheNewHeaderSize+i*ldCacheNewEntrySize:]
		binary.NativeEndian.PutUint32(entry[0:], 0x0303)
		binary.NativeEndian.PutUint32(entry[4:], offsets[i][0])
		binary.NativeEndian.PutUint32(entry[8:], offsets[i][1])
	}
	data = append(data, strtab...)
	if !old {
		return data
	}
	// One old-format entry leaves the new header 4 bytes short of alignment.
	prefix := make([]byte, ldCacheOldHeaderSize+ldCacheOldEntrySize+4)
	copy(prefix, ldCacheOldMagic)
	binary.NativeEndian.PutUint32(prefix[12:], 1)
	return append(prefix, data...)
}

func TestLdCacheLookup(t *testing.T) {
	entries := [][2]string{
		{"libc.so.6", "/lib/x86_64-linux-gnu/libc.so.6"},
		{"libcuda.so.1", "/usr/lib32/libcuda.so.1"},
		{"libcuda.so.1", "/opt/nvidia/lib64/libcuda.so.1"},
	}
	want := []string{"/usr/lib32/libcuda.so.1", "/opt/nvidia/lib64/libcuda.so.1"}
	for _, old := range []bool{false, true} {
		cache := ldCacheFixture(old, entries)
		if got := ldCacheLookup(cache, "libcuda.so.1"); !slices.Equal(got, want) {
			t.Errorf("old=%v: lookup = %q, want %q", old, got, want)
		}
		if got := ldCacheLookup(cache, "libnvidia-encode.so.1"); got != nil {
			t.Errorf("old=%v: absent soname found %q", old, got)
		}
		for _, cut := range []int{8, ldCacheNewHeaderSize, len(cache) - 5} {
			_ = ldCacheLookup(cache[:cut], "libcuda.so.1") // truncation must not panic
		}
	}
	if got := ldCacheLookup([]byte("not a cache"), "libcuda.so.1"); got != nil {
		t.Errorf("garbage cache found %q", got)
	}
}

// TestNVIDIALibraryRulesGrantDriverDirsOutsideRuntimeTrees pins CORE-2186:
// each NVIDIA driver library is found in the loader's order (LD_LIBRARY_PATH,
// the ld.so.cache, then the NixOS driver directory), a candidate of another
// machine is passed over, and the grant is read+execute on the resolved
// file's directory, once, only when no runtime grant already covers it.
func TestNVIDIALibraryRulesGrantDriverDirsOutsideRuntimeTrees(t *testing.T) {
	root := t.TempDir()
	setNVIDIAPaths(t, root)
	envDir := filepath.Join(root, "env")
	encodeDir := filepath.Join(root, "nix", "store", "nvidia-x11", "lib")
	optDir := filepath.Join(root, "opt", "nvidia", "lib64")
	lib32 := filepath.Join(root, "usr", "lib32", "libcuda.so.1")
	fakeELF(t, filepath.Join(encodeDir, "libnvidia-encode.so.570"), 0)
	fakeELF(t, filepath.Join(encodeDir, "libnvidia-ptxjitcompiler.so.570"), 0)
	fakeELF(t, filepath.Join(optDir, "libcuda.so.1"), 0)
	fakeELF(t, lib32, elf.EM_386)
	nixDir := nvidiaDriverLibDirs[0]
	for link, target := range map[string]string{
		filepath.Join(envDir, "libnvidia-encode.so.1"):         filepath.Join(encodeDir, "libnvidia-encode.so.570"),
		filepath.Join(nixDir, "libnvidia-ptxjitcompiler.so.1"): filepath.Join(encodeDir, "libnvidia-ptxjitcompiler.so.570"),
		filepath.Join(nixDir, "libcuda.so.1"):                  filepath.Join(encodeDir, "missing.so"),
	} {
		if err := os.MkdirAll(filepath.Dir(link), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	cache := ldCacheFixture(false, [][2]string{{"libcuda.so.1", lib32}, {"libcuda.so.1", filepath.Join(optDir, "libcuda.so.1")}})
	if err := os.MkdirAll(filepath.Dir(ldSoCachePath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ldSoCachePath, cache, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LD_LIBRARY_PATH", "relative:"+filepath.Join(root, "empty")+":"+envDir)
	real := func(p string) string {
		r, err := filepath.EvalSymlinks(p)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, abi := range []int{1, 5} {
		access := readAccess() | (handledAccess(abi) & unix.LANDLOCK_ACCESS_FS_EXECUTE)
		got := nvidiaLibraryRules(abi, "/usr/bin/ffmpeg")
		want := []landlockRule{
			{path: real(optDir), access: access, optional: true},
			{path: real(encodeDir), access: access, optional: true},
		}
		if !slices.Equal(got, want) {
			t.Errorf("ABI %d library rules = %+v, want %+v", abi, got, want)
		}
	}
	// A driver directory the binary's own grant already covers adds nothing.
	got := nvidiaLibraryRules(5, filepath.Join(optDir, "ffmpeg"))
	if len(got) != 1 || got[0].path != real(encodeDir) {
		t.Errorf("rules with the driver beside ffmpeg = %+v, want only %q", got, real(encodeDir))
	}
	// Only an NVENC or CUDA job gets them.
	for _, rule := range ffmpegRules(nil, nil, "/usr/bin/ffmpeg", 5, gpuGrant{dri: true}) {
		if strings.HasPrefix(rule.path, real(root)) {
			t.Errorf("ruleset without --nvidia grants driver directory %q", rule.path)
		}
	}
	nvidiaRules := ffmpegRules(nil, nil, "/usr/bin/ffmpeg", 5, gpuGrant{nvidia: true})
	if !slices.ContainsFunc(nvidiaRules, func(r landlockRule) bool { return r.path == real(optDir) }) {
		t.Errorf("--nvidia ruleset lacks driver directory %q", real(optDir))
	}
}

// TestNVIDIALibraryRulesWithoutDriverGrantNothing proves a host whose driver
// libraries sit in the runtime trees, or that has none, gets no library rule.
func TestNVIDIALibraryRulesWithoutDriverGrantNothing(t *testing.T) {
	setNVIDIAPaths(t, filepath.Join(t.TempDir(), "absent"))
	t.Setenv("LD_LIBRARY_PATH", "")
	if got := nvidiaLibraryRules(5, "/usr/bin/ffmpeg"); len(got) != 0 {
		t.Errorf("library rules on a host without the driver = %+v", got)
	}
}

// TestFFmpegRulesGrantNVIDIAPathsOnlyWithNVIDIA pins the CORE-2182 ruleset:
// without --nvidia nothing NVIDIA is granted, --dri alone grants none of it,
// and with --nvidia exactly the control, unified-memory and per-GPU nodes get
// file-valid read/write (plus device ioctl from ABI 5), the driver's procfs
// directory is read-only, and so is the one GPU sysfs directory that resolves
// beneath /sys/devices. The display, tools and MIG nodes are never granted.
func TestFFmpegRulesGrantNVIDIAPathsOnlyWithNVIDIA(t *testing.T) {
	root := nvidiaFixture(t)
	nvidia := func(rules []landlockRule) map[string]landlockRule {
		out := map[string]landlockRule{}
		for _, rule := range rules {
			if strings.HasPrefix(rule.path, root) {
				out[rule.path] = rule
			}
		}
		return out
	}
	for _, gpu := range []gpuGrant{{}, {dri: true}} {
		if got := nvidia(ffmpegRules([]string{"/media"}, []string{"/out"}, "/usr/bin/ffmpeg", 5, gpu)); len(got) != 0 {
			t.Fatalf("ruleset with %+v grants NVIDIA paths: %v", gpu, got)
		}
	}
	dev := filepath.Join(root, "dev")
	proc := filepath.Join(root, "proc", "driver", "nvidia")
	sysfsGPU := filepath.Join(root, "sys", "devices", "pci0000:00", "0000:01:00.0")
	for _, abi := range []int{1, 3, 4, 5, 6} {
		rules := ffmpegRules(nil, nil, "/usr/bin/ffmpeg", abi, gpuGrant{nvidia: true})
		for _, rule := range rules {
			if rule.path == driDir || strings.HasPrefix(rule.path, driDir+"/") {
				t.Errorf("ABI %d: --nvidia alone grants DRI path %q", abi, rule.path)
			}
		}
		fileRW := uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE)
		if abi >= 5 {
			fileRW |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
		}
		want := map[string]landlockRule{
			proc:     {path: proc, access: readAccess(), optional: true},
			sysfsGPU: {path: sysfsGPU, access: readAccess(), optional: true},
		}
		for _, node := range []string{"nvidiactl", "nvidia-uvm", "nvidia0", "nvidia1"} {
			path := filepath.Join(dev, node)
			want[path] = landlockRule{path: path, access: fileRW, optional: true}
		}
		if got := nvidia(rules); !maps.Equal(got, want) {
			t.Errorf("ABI %d NVIDIA rules = %+v, want %+v", abi, got, want)
		}
	}
}

// TestNVIDIARulesOnMissingPathsGrantNoGPU proves a host without the NVIDIA
// driver gets no per-GPU node or sysfs rule, and that every NVIDIA rule is
// optional, so its absence never fails the job's confinement.
func TestNVIDIARulesOnMissingPathsGrantNoGPU(t *testing.T) {
	setNVIDIAPaths(t, filepath.Join(t.TempDir(), "absent"))
	for _, rule := range nvidiaDeviceRules(5) {
		if !rule.optional {
			t.Errorf("NVIDIA rule %q is mandatory", rule.path)
		}
		if isNVIDIAGPUNode(filepath.Base(rule.path)) || strings.Contains(rule.path, "/sys/") {
			t.Errorf("GPU path %q granted on a host without one", rule.path)
		}
	}
}

func TestIsNVIDIAGPUNode(t *testing.T) {
	for name, want := range map[string]bool{
		"nvidia0": true, "nvidia12": true, "nvidia": false, "nvidiactl": false, "nvidia-uvm": false,
		"nvidia-modeset": false, "nvidia1a": false, "nvidia-caps": false, "xnvidia0": false,
	} {
		if got := isNVIDIAGPUNode(name); got != want {
			t.Errorf("isNVIDIAGPUNode(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestNVIDIADeviceRulesAreLandlockValid installs the NVIDIA rules into a real
// ruleset, with /dev/null standing in for the character-device nodes, which
// reject directory rights with EINVAL.
func TestNVIDIADeviceRulesAreLandlockValid(t *testing.T) {
	abi := landlockABI()
	if abi < 1 {
		t.Skip("Landlock is unavailable on this kernel")
	}
	root := nvidiaFixture(t)
	for _, node := range []string{"nvidiactl", "nvidia-uvm", "nvidia0"} {
		path := filepath.Join(root, "dev", node)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/dev/null", path); err != nil {
			t.Fatal(err)
		}
	}
	attr := landlockFilesystemRulesetAttr(handledAccess(abi))
	rulesetFD, err := landlockCreateRuleset(&attr)
	if err != nil {
		t.Fatalf("landlockCreateRuleset: %v", err)
	}
	defer unix.Close(rulesetFD)
	for _, rule := range nvidiaDeviceRules(abi) {
		if err := addPathBeneath(rulesetFD, rule.path, rule.access); err != nil {
			t.Errorf("rule %q (access %#x) rejected: %v", rule.path, rule.access, err)
		}
	}
}

// TestLandlockNVIDIAGrantEnforced runs the confinement for real in a child:
// with --nvidia the granted nodes open read-write and the driver's procfs and
// the GPU's sysfs directory read but never write, while the display, tools and
// MIG nodes, a /dev listing, another PCI device and the link's outside target
// stay denied; without --nvidia every NVIDIA path is denied.
func TestLandlockNVIDIAGrantEnforced(t *testing.T) {
	if os.Getenv("BEAMFALL_LANDLOCK_NVIDIA_HELPER") == "1" {
		runtime.LockOSThread()
		root := os.Getenv("BEAMFALL_LANDLOCK_NVIDIA_ROOT")
		setNVIDIAPaths(t, root)
		withNVIDIA := os.Getenv("BEAMFALL_LANDLOCK_NVIDIA") == "1"
		if err := applyConfinement(nil, nil, os.Args[0], gpuGrant{nvidia: withNVIDIA}); err != nil {
			os.Exit(3)
		}
		openErr := func(path string, flag int) error {
			f, err := os.OpenFile(filepath.Join(root, path), flag, 0) // #nosec G304 G703 -- fixture paths beneath a temporary directory
			if err == nil {
				_ = f.Close()
			}
			return err
		}
		denied := func(err error) bool { return errors.Is(err, os.ErrPermission) }
		_, listErr := os.ReadDir(filepath.Join(root, "dev"))
		alwaysDenied := []error{
			openErr("dev/nvidia-modeset", os.O_RDWR), openErr("dev/nvidia-uvm-tools", os.O_RDWR),
			openErr("dev/nvidia-caps/nvidia-cap1", os.O_RDONLY), openErr("dev/nvidia1a", os.O_RDONLY),
			openErr("dev/sda", os.O_RDONLY), listErr,
			openErr("proc/driver/nvidia/params", os.O_WRONLY),
			openErr("sys/devices/pci0000:00/0000:01:00.0/numa_node", os.O_WRONLY),
			openErr("sys/devices/pci0000:00/0000:00:02.0/vendor", os.O_RDONLY),
			openErr("outside/secret", os.O_RDONLY),
		}
		for _, err := range alwaysDenied {
			if !denied(err) {
				os.Exit(4)
			}
		}
		granted := []error{
			openErr("dev/nvidiactl", os.O_RDWR), openErr("dev/nvidia-uvm", os.O_RDWR),
			openErr("dev/nvidia0", os.O_RDWR), openErr("dev/nvidia1", os.O_RDWR),
			openErr("proc/driver/nvidia/params", os.O_RDONLY),
			openErr("proc/driver/nvidia/gpus/0000:01:00.0/information", os.O_RDONLY),
			openErr("sys/devices/pci0000:00/0000:01:00.0/numa_node", os.O_RDONLY),
		}
		for _, err := range granted {
			if withNVIDIA && err != nil {
				os.Exit(5)
			}
			if !withNVIDIA && !denied(err) {
				os.Exit(6)
			}
		}
		os.Exit(0)
	}
	if landlockABI() < 1 {
		t.Skip("Landlock is unavailable on this kernel")
	}
	root := nvidiaFixture(t)
	for _, withNVIDIA := range []string{"1", "0"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLandlockNVIDIAGrantEnforced$") // #nosec G204 G702 -- re-execs this test binary
		cmd.Env = append(os.Environ(), "BEAMFALL_LANDLOCK_NVIDIA_HELPER=1",
			"BEAMFALL_LANDLOCK_NVIDIA="+withNVIDIA, "BEAMFALL_LANDLOCK_NVIDIA_ROOT="+root)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("--nvidia=%s child: %v %s", withNVIDIA, err, out)
		}
	}
}

func TestWarnIfFFmpegLandlockUnavailable(t *testing.T) {
	prev := ffmpegLandlockABI
	t.Cleanup(func() { ffmpegLandlockABI = prev })

	for _, tc := range []struct {
		name     string
		abi      int
		wantWarn bool
	}{
		{name: "no landlock", abi: 0, wantWarn: true},
		{name: "partial landlock abi 2", abi: 2, wantWarn: true},
		{name: "required landlock abi 3", abi: 3, wantWarn: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ffmpegLandlockABI = func() int { return tc.abi }
			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, nil))
			warnIfFFmpegLandlockUnavailable(logger)
			got := buf.String()
			if tc.wantWarn && !strings.Contains(got, "level=WARN") {
				t.Fatalf("expected WARN log for abi=%d, got %q", tc.abi, got)
			}
			if !tc.wantWarn && got != "" {
				t.Fatalf("expected no log for abi=%d, got %q", tc.abi, got)
			}
		})
	}
}
