//go:build linux

package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/beamfall/core/internal/integrationhost"
)

// applyConfinement restricts this process's filesystem reach to exactly the
// directories an ffmpeg/ffprobe job needs, using Linux landlock:
// roPaths read-only, rwPaths read-write, plus the read+execute paths every
// process needs to actually run ffmpeg (the binary's own directory, the shared
// library and dynamic-loader directories) and a write grant for /dev/null (the
// null muxer's sink). After landlock_restrict_self, any open() outside the
// granted tree is denied by the kernel — a malicious media file exploiting
// ffmpeg cannot read or write elsewhere.
//
// Confinement is best-effort with respect to kernel support: when landlock is
// unavailable (kernel < 5.13, or disabled at boot) the ruleset-creation syscall
// returns ENOSYS/EOPNOTSUPP and confinement is skipped rather than failing the
// transcode — the rlimits still apply, and the operator gets defense-in-depth
// where the kernel offers it, never a broken job where it does not. The handled
// access set is masked to the kernel's reported landlock ABI so newer access
// bits never make create_ruleset reject the request on an older kernel.
//
// gpu adds the device grants a QSV or VA-API job (hardwareDeviceRules) or an
// NVENC or CUDA job (nvidiaDeviceRules) needs; every other job runs without
// them.
func applyConfinement(roPaths, rwPaths []string, binary string, gpu gpuGrant) error {
	return applyFFmpegConfinement(roPaths, rwPaths, binary, gpu, false)
}

// applyRequiredConfinement is applyConfinement with kernel support made a
// precondition: a kernel without landlock, or with a landlock ABI below
// requiredLandlockMinABI that cannot fence truncate(2), refuses the launch
// rather than running the child on rlimits or a partial ruleset. The
// encrypted-library pipe transcode uses it (--require-landlock), because that
// child reads decrypted bytes.
func applyRequiredConfinement(roPaths, rwPaths []string, binary string, gpu gpuGrant) error {
	return applyFFmpegConfinement(roPaths, rwPaths, binary, gpu, true)
}

// errLandlockRequired reports a mandatory confinement the kernel cannot give.
var errLandlockRequired = errors.New("landlock confinement is required but unavailable on this kernel")

// ffmpegLandlockABI is the kernel-support probe for the ffmpeg shim, held as a
// seam so the required-confinement refusal is testable on a landlock kernel.
var ffmpegLandlockABI = landlockABI

// warnIfFFmpegLandlockUnavailable logs a startup warning on Linux hosts whose
// kernel cannot enforce Landlock ABI >= requiredLandlockMinABI. Ordinary media
// jobs fall back to rlimits (or a partial Landlock ruleset), while
// encrypted-library pipe transcodes remain refused.
func warnIfFFmpegLandlockUnavailable(logger *slog.Logger) {
	if logger == nil {
		return
	}
	abi := ffmpegLandlockABI()
	if abi < 1 {
		logger.Warn(
			"ffmpeg landlock confinement unavailable on this kernel; ordinary media jobs will run with rlimits only while encrypted-library pipe transcodes remain refused",
			"landlock_abi", abi,
			"required_abi", requiredLandlockMinABI,
		)
		return
	}
	if !requiredLandlockEnforceable(abi) {
		logger.Warn(
			"ffmpeg landlock kernel ABI below required minimum; ordinary media jobs use partial landlock ruleset while encrypted-library pipe transcodes remain refused",
			"landlock_abi", abi,
			"required_abi", requiredLandlockMinABI,
		)
	}
}

func applyFFmpegConfinement(roPaths, rwPaths []string, binary string, gpu gpuGrant, required bool) error {
	abi := ffmpegLandlockABI()
	if required && !requiredLandlockEnforceable(abi) {
		if abi < 1 {
			return errLandlockRequired
		}
		return fmt.Errorf("%w: kernel landlock ABI %d cannot fence truncate(2), need ABI %d or later",
			errLandlockRequired, abi, requiredLandlockMinABI)
	}
	if abi < 1 {
		// Landlock not supported on this kernel: rlimits carry the weight.
		return nil
	}

	attr := landlockFilesystemRulesetAttr(handledAccess(abi))
	rulesetFD, err := landlockCreateRuleset(&attr)
	if err != nil {
		if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
			if required {
				return errLandlockRequired
			}
			return nil
		}
		return fmt.Errorf("landlock_create_ruleset: %w", err)
	}
	defer unix.Close(rulesetFD)

	for _, rule := range ffmpegRules(roPaths, rwPaths, binary, abi, gpu) {
		add := addPathRule
		if rule.optional {
			add = addPathRuleOptional
		}
		if err := add(rulesetFD, rule.path, rule.access); err != nil {
			return err
		}
	}

	// PR_SET_NO_NEW_PRIVS is a precondition of landlock_restrict_self for an
	// unprivileged process: it stops a later setuid binary from regaining
	// privileges the ruleset would otherwise be bypassed by.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", err)
	}
	if err := landlockRestrictSelf(rulesetFD); err != nil {
		return fmt.Errorf("landlock_restrict_self: %w", err)
	}
	return nil
}

// landlockRule is one PATH_BENEATH grant. An optional rule's path may be
// absent on this host, and is then skipped; a job path must exist.
type landlockRule struct {
	path     string
	access   uint64
	optional bool
}

// ffmpegRules is the complete ffmpeg-shim ruleset for one job, computed before
// any of it is installed so its contents are testable.
func ffmpegRules(roPaths, rwPaths []string, binary string, abi int, gpu gpuGrant) []landlockRule {
	handled := handledAccess(abi)
	read := readAccess()
	var rules []landlockRule
	// Read-only grants: the job's input directories.
	for _, p := range roPaths {
		rules = append(rules, landlockRule{path: p, access: read})
	}
	// Read-write grants: the job's output directories.
	for _, p := range rwPaths {
		rules = append(rules, landlockRule{path: p, access: read | writeAccessFor(abi)})
	}
	// Read+execute grants for the runtime: the binary's directory and the
	// system library/loader directories, so ffmpeg and its shared objects load.
	for _, p := range runtimePaths(binary) {
		rules = append(rules, landlockRule{path: p, access: read | (handled & unix.LANDLOCK_ACCESS_FS_EXECUTE), optional: true})
	}
	// Runtime configuration is granted file-by-file (or by the smallest known
	// data directory), never by exposing the whole /etc tree.
	for _, p := range runtimeConfigPaths() {
		rules = append(rules, landlockRule{path: p, access: unix.LANDLOCK_ACCESS_FS_READ_FILE, optional: true})
	}
	for _, p := range runtimeDataPaths() {
		rules = append(rules, landlockRule{path: p, access: read, optional: true})
	}
	// /dev/null is the null muxer's only write sink (waveform analysis).
	rules = append(rules, landlockRule{path: "/dev/null", access: nullDeviceAccess(), optional: true})
	if gpu.dri {
		rules = append(rules, hardwareDeviceRules(abi)...)
	}
	if gpu.nvidia {
		rules = append(rules, nvidiaDeviceRules(abi)...)
		rules = append(rules, nvidiaLibraryRules(abi, binary)...)
	}
	return rules
}

// The GPU paths a QSV or VA-API job opens, held as variables so a test can
// point them at a fixture tree.
var (
	driDir           = "/dev/dri"
	openCLVendorsDir = "/etc/OpenCL/vendors"
)

// hardwareDeviceRules grants what VA-API, QSV and the OpenCL tone-map need and
// no more (CORE-2158): listing of the DRI directory, so libva and oneVPL can
// enumerate adapters; read, write and device ioctl on each render node, which
// the kernel designs for unprivileged compute and encode; and read-only access
// to the OpenCL ICD registry, whose .icd files name the vendor library under
// the already granted /usr/lib; and read-only access to each render node's own
// PCI device directory in sysfs, where libdrm's drmGetDevice2 reads the vendor,
// device and subsystem IDs that the iHD and Mesa drivers refuse to initialize
// without. The DRM primary (card*) nodes carry modesetting and are never
// granted, nor is any other part of /sys. Every path is optional: a host without
// a GPU or an ICD gets no rule, and the probe that runs under this same ruleset
// then reports the chain unavailable.
func hardwareDeviceRules(abi int) []landlockRule {
	rules := []landlockRule{{path: driDir, access: unix.LANDLOCK_ACCESS_FS_READ_DIR, optional: true}}
	nodes, _ := filepath.Glob(filepath.Join(driDir, "renderD*")) // only ErrBadPattern, and the pattern is fixed
	for _, node := range nodes {
		rules = append(rules, landlockRule{path: node, access: gpuNodeAccess(abi), optional: true})
		if dev, ok := renderNodeSysfsDevice(node); ok {
			rules = append(rules, landlockRule{path: dev, access: readAccess(), optional: true})
		}
	}
	return append(rules, landlockRule{path: openCLVendorsDir, access: readAccess(), optional: true})
}

// renderNodeSysfsDevice resolves a render node to the sysfs directory of the
// device behind it (/sys/dev/char/MAJOR:MINOR/device, symlinks followed, which
// is a /sys/devices/pci… directory on a PCI GPU). It runs before confinement,
// so the shim can still stat and resolve; landlock checks the opened file's
// resolved path, which is why the grant names the link's target. It is a
// variable so a test can map fixture nodes to fixture directories.
var renderNodeSysfsDevice = func(node string) (string, bool) {
	var st unix.Stat_t
	if err := unix.Stat(node, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFCHR {
		return "", false
	}
	link := fmt.Sprintf("/sys/dev/char/%d:%d/device", unix.Major(st.Rdev), unix.Minor(st.Rdev))
	dev, err := filepath.EvalSymlinks(link)
	if err != nil {
		return "", false
	}
	return dev, true
}

// The NVIDIA paths an NVENC or CUDA job opens, held as variables so a test can
// point them at a fixture tree.
var (
	nvidiaDevDir  = "/dev"
	nvidiaProcDir = "/proc/driver/nvidia"
	sysfsDir      = "/sys"
)

// nvidiaDeviceRules grants what libcuda needs to initialize a GPU for NVENC
// and the CUDA tone-map, and no more (CORE-2182): read, write and device ioctl
// on the control node (nvidiactl), the unified-memory node CUDA allocates
// through (nvidia-uvm) and each GPU node (nvidia0, nvidia1, …), opened by name,
// so /dev is never listable; read-only access to /proc/driver/nvidia, where
// libcuda reads the driver parameters and version and enumerates the GPUs; and
// read-only access to each GPU's own sysfs PCI device directory. Never granted:
// nvidia-modeset (display only, which NVIDIA's own container runtime withholds
// from compute and video workloads), nvidia-uvm-tools (the profiler event
// interface), the nvidia-caps MIG nodes, and the rest of /dev, /proc and /sys.
// The driver libraries (libcuda, libnvidia-encode, the PTX JIT) load from the
// library trees runtimePaths grants, or from the directory nvidiaLibraryRules
// adds for a driver installed elsewhere. /dev/nvidia-uvm is not created here: a
// confined job runs with no_new_privs, so the setuid nvidia-modprobe cannot
// create it, and the server's startup probe log names a missing node instead
// (ffmpeg.NVENCUnavailableReason). The CUDA JIT cache (~/.nv/ComputeCache) is
// deliberately left unwritable: a cache shared across jobs would be a
// persistent write path one job could leave code in for the next, so the PTX
// JIT compiles ffmpeg's few CUDA filter kernels in memory on every job.
// Every path is optional: a host without the driver gets no rule, and the
// probe that runs under this same ruleset then reports NVENC unavailable.
func nvidiaDeviceRules(abi int) []landlockRule {
	nodes := []string{filepath.Join(nvidiaDevDir, "nvidiactl"), filepath.Join(nvidiaDevDir, "nvidia-uvm")}
	matches, _ := filepath.Glob(filepath.Join(nvidiaDevDir, "nvidia[0-9]*")) // only ErrBadPattern, and the pattern is fixed
	for _, node := range matches {
		if isNVIDIAGPUNode(filepath.Base(node)) {
			nodes = append(nodes, node)
		}
	}
	var rules []landlockRule
	for _, node := range nodes {
		rules = append(rules, landlockRule{path: node, access: gpuNodeAccess(abi), optional: true})
	}
	rules = append(rules, landlockRule{path: nvidiaProcDir, access: readAccess(), optional: true})
	for _, dev := range nvidiaGPUSysfsDevices() {
		rules = append(rules, landlockRule{path: dev, access: readAccess(), optional: true})
	}
	return rules
}

// isNVIDIAGPUNode reports whether name is a per-GPU node, "nvidia" followed by
// the minor number alone, so no other nvidia-prefixed entry matches.
func isNVIDIAGPUNode(name string) bool {
	minor, ok := strings.CutPrefix(name, "nvidia")
	if !ok || minor == "" {
		return false
	}
	for _, c := range minor {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// nvidiaGPUSysfsDevices resolves each GPU the driver lists under
// /proc/driver/nvidia/gpus (one directory per PCI bus ID) to its sysfs device
// directory. NVIDIA nodes are registered without a sysfs class device, so
// /sys/dev/char has no entry for them, unlike a render node. Only a target
// beneath /sys/devices is returned. It runs before confinement, and landlock
// checks the resolved path, which is why the grant names the link's target.
func nvidiaGPUSysfsDevices() []string {
	entries, err := os.ReadDir(filepath.Join(nvidiaProcDir, "gpus"))
	if err != nil {
		return nil
	}
	devicesRoot, err := filepath.EvalSymlinks(filepath.Join(sysfsDir, "devices"))
	if err != nil {
		return nil
	}
	var devs []string
	for _, entry := range entries {
		dev, err := filepath.EvalSymlinks(filepath.Join(sysfsDir, "bus", "pci", "devices", entry.Name()))
		if err == nil && strings.HasPrefix(dev, devicesRoot+string(filepath.Separator)) {
			devs = append(devs, dev)
		}
	}
	return devs
}

// nvidiaDriverLibraries are the driver libraries a confined NVENC or CUDA job
// loads: libcuda (cuInit), libnvidia-encode (NVENC) and the PTX JIT compiler
// libcuda loads for ffmpeg's CUDA filter kernels.
var nvidiaDriverLibraries = []string{"libcuda.so.1", "libnvidia-encode.so.1", "libnvidia-ptxjitcompiler.so.1"}

// The loader inputs nvidiaLibraryRules reads, held as variables so a test can
// point them at fixtures. nvidiaDriverLibDirs are driver directories no loader
// default names but distribution builds of ffmpeg are linked against: NixOS
// exposes the running driver at /run/opengl-driver/lib.
var (
	ldSoCachePath       = "/etc/ld.so.cache"
	nvidiaDriverLibDirs = []string{"/run/opengl-driver/lib"}
	selfExecutable      = "/proc/self/exe"
)

// nvidiaLibraryRules grants read and execute on the directory each NVIDIA
// driver library resolves to, when runtimePaths does not already cover it
// (CORE-2186): a vendor driver under /opt registered with ldconfig, or NixOS's
// /run/opengl-driver/lib, whose entries link into /nix/store. Each library is
// looked up in the dynamic loader's order, first match wins: LD_LIBRARY_PATH,
// which the exec'd ffmpeg inherits, then /etc/ld.so.cache, then
// nvidiaDriverLibDirs. A candidate counts only when it is an ELF object of this
// process's class and machine, as the loader requires, so a 32-bit libcuda
// listed in the cache is passed over. The grant names the directory of the
// symlink-resolved file, because landlock checks the opened file's real path,
// and nothing wider: the PTX JIT and libcuda's other helpers sit beside it. A
// library found nowhere or already beneath a runtime grant adds no rule, and
// the root directory is never granted.
func nvidiaLibraryRules(abi int, binary string) []landlockRule {
	class, machine, ok := elfIdentity(selfExecutable)
	if !ok {
		return nil
	}
	var covered []string
	for _, p := range runtimePaths(binary) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			covered = append(covered, real)
		}
	}
	access := readAccess() | (handledAccess(abi) & unix.LANDLOCK_ACCESS_FS_EXECUTE)
	var rules []landlockRule
	for _, lib := range nvidiaDriverLibraries {
		dir, ok := nvidiaLibraryDir(lib, class, machine)
		if !ok || dir == "/" || beneathAny(dir, covered) {
			continue
		}
		covered = append(covered, dir)
		rules = append(rules, landlockRule{path: dir, access: access, optional: true})
	}
	return rules
}

// nvidiaLibraryDir returns the real directory of the first loadable lib on the
// loader's search order (see nvidiaLibraryRules).
func nvidiaLibraryDir(lib string, class elf.Class, machine elf.Machine) (string, bool) {
	var candidates []string
	for _, dir := range filepath.SplitList(os.Getenv("LD_LIBRARY_PATH")) {
		if filepath.IsAbs(dir) {
			candidates = append(candidates, filepath.Join(dir, lib))
		}
	}
	if cache, err := os.ReadFile(ldSoCachePath); err == nil {
		candidates = append(candidates, ldCacheLookup(cache, lib)...)
	}
	for _, dir := range nvidiaDriverLibDirs {
		candidates = append(candidates, filepath.Join(dir, lib))
	}
	for _, candidate := range candidates {
		real, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			continue
		}
		if c, m, ok := elfIdentity(real); ok && c == class && m == machine {
			return filepath.Dir(real), true
		}
	}
	return "", false
}

// elfIdentity reads an ELF object's class and machine.
func elfIdentity(path string) (elf.Class, elf.Machine, bool) {
	f, err := elf.Open(path)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	return f.Class, f.Machine, true
}

// beneathAny reports whether dir is one of roots or lies beneath one.
func beneathAny(dir string, roots []string) bool {
	for _, root := range roots {
		if dir == root || strings.HasPrefix(dir, strings.TrimSuffix(root, "/")+"/") {
			return true
		}
	}
	return false
}

// The glibc loader cache layout (glibc elf/cache.h): an optional old-format
// header "ld.so-1.7.0" with 12-byte entries, then the new-format header,
// 8-byte aligned, with 24-byte entries whose key and value are string offsets
// from the new header's start.
const (
	ldCacheOldMagic      = "ld.so-1.7.0"
	ldCacheNewMagic      = "glibc-ld.so.cache1.1"
	ldCacheOldHeaderSize = 16
	ldCacheOldEntrySize  = 12
	ldCacheNewHeaderSize = 48
	ldCacheNewEntrySize  = 24
)

// ldCacheLookup returns the paths /etc/ld.so.cache maps the soname lib to, in
// cache order. A cache it cannot parse yields nothing.
func ldCacheLookup(cache []byte, lib string) []string {
	start := 0
	if bytes.HasPrefix(cache, []byte(ldCacheOldMagic)) {
		if len(cache) < ldCacheOldHeaderSize {
			return nil
		}
		n := int(binary.NativeEndian.Uint32(cache[12:16]))
		start = (ldCacheOldHeaderSize + n*ldCacheOldEntrySize + 7) &^ 7
	}
	if start < 0 || start+ldCacheNewHeaderSize > len(cache) || !bytes.HasPrefix(cache[start:], []byte(ldCacheNewMagic)) {
		return nil
	}
	data := cache[start:]
	n := int(binary.NativeEndian.Uint32(data[20:24]))
	var paths []string
	for i := 0; i < n; i++ {
		entry := ldCacheNewHeaderSize + i*ldCacheNewEntrySize
		if entry+ldCacheNewEntrySize > len(data) {
			break
		}
		key, okKey := ldCacheString(data, binary.NativeEndian.Uint32(data[entry+4:]))
		value, okValue := ldCacheString(data, binary.NativeEndian.Uint32(data[entry+8:]))
		if okKey && okValue && key == lib {
			paths = append(paths, value)
		}
	}
	return paths
}

// ldCacheString reads the NUL-terminated string at off.
func ldCacheString(data []byte, off uint32) (string, bool) {
	if uint64(off) >= uint64(len(data)) {
		return "", false
	}
	end := bytes.IndexByte(data[off:], 0)
	if end < 0 {
		return "", false
	}
	return string(data[off : int(off)+end]), true
}

// gpuNodeAccess is the file-valid access set for a GPU device node, a DRM
// render node or an NVIDIA node (a character device, which rejects directory
// rights with EINVAL). Device ioctl is a handled right only from landlock ABI
// 5; below that the kernel does not fence ioctl at all.
func gpuNodeAccess(abi int) uint64 {
	return unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		(handledAccess(abi) & unix.LANDLOCK_ACCESS_FS_IOCTL_DEV)
}

// localInferenceLandlockABI is the kernel-support probe, held as a seam so the
// refusal branch below can be exercised on a kernel that does support landlock.
var localInferenceLandlockABI = landlockABI

// applyLocalInferenceConfinement enforces the ADR-0127 §1 deny-all profile on
// the local inference child. It differs from applyConfinement in two ways that
// the audit finding turns on:
//
//   - It FAILS CLOSED. Where the ffmpeg shim treats a kernel without landlock as
//     "rlimits carry the weight", local inference refuses to launch: an
//     unenforceable profile is an unavailable capability, not a degraded one.
//     The refusal threshold is the ABI that can actually enforce what this
//     profile promises, not merely the ABI that accepts a ruleset: below
//     integrationhost.LocalInferenceMinLandlockABI the handled set carries no
//     LANDLOCK_ACCESS_FS_TRUNCATE bit, so the read-only roots would remain
//     emptiable through truncate(2) and open(O_TRUNC).
//   - Its inventory is exactly the three declared roots plus the exec target and
//     the loader directories. The ffmpeg policy's /etc configuration files, TLS
//     and font trees, and /dev/null sink are deliberately absent — the v1 profile
//     is CPU-only with no network and needs none of them, so host configuration
//     and credential paths stay unreachable.
//
// Every grant here is required, never optional: a declared root that cannot be
// opened is a refusal, because a ruleset missing one of its roots is an
// incomplete policy.
func applyLocalInferenceConfinement(roPaths, rwPaths []string, binary string) error {
	abi := localInferenceLandlockABI()
	if abi < 1 {
		return fmt.Errorf("%w: kernel reports no landlock support",
			integrationhost.ErrLocalInferenceConfinementUnavailable)
	}
	if !integrationhost.LocalInferenceLandlockEnforceable(abi) {
		return fmt.Errorf("%w: kernel landlock ABI %d cannot fence truncate on the read-only roots (need >= %d)",
			integrationhost.ErrLocalInferenceConfinementUnavailable, abi, integrationhost.LocalInferenceMinLandlockABI)
	}

	handled := handledAccess(abi)
	readAccess := readAccess()
	writeAccess := writeAccessFor(abi)
	execAccess := handled & unix.LANDLOCK_ACCESS_FS_EXECUTE

	attr := landlockFilesystemRulesetAttr(handled)
	rulesetFD, err := landlockCreateRuleset(&attr)
	if err != nil {
		return fmt.Errorf("%w: landlock_create_ruleset: %w",
			integrationhost.ErrLocalInferenceConfinementUnavailable, err)
	}
	defer unix.Close(rulesetFD)

	for _, p := range roPaths {
		if err := addPathRule(rulesetFD, p, readAccess); err != nil {
			return err
		}
	}
	for _, p := range rwPaths {
		if err := addPathRule(rulesetFD, p, readAccess|writeAccess); err != nil {
			return err
		}
	}
	// The exec target is granted on its own inode, not on its directory, so a
	// sibling binary in the same directory stays unreachable.
	if err := addPathRule(rulesetFD, binary, unix.LANDLOCK_ACCESS_FS_READ_FILE|execAccess); err != nil {
		return err
	}
	for _, p := range integrationhost.LocalInferenceLoaderDirs() {
		if err := addPathRule(rulesetFD, p, readAccess|execAccess); err != nil {
			return err
		}
	}

	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", err)
	}
	if err := landlockRestrictSelf(rulesetFD); err != nil {
		return fmt.Errorf("landlock_restrict_self: %w", err)
	}
	return nil
}

// runtimePaths returns the read+execute directories ffmpeg needs at runtime: its
// own directory plus the standard shared-library and dynamic-loader locations.
// Granting whole directories (not individual files) keeps the rule count small
// and tolerates distro layout differences; a path that does not exist on this
// host is skipped by addPathRuleOptional.
func runtimePaths(binary string) []string {
	dirs := []string{
		filepath.Dir(binary),
		"/usr/bin", "/bin",
		"/usr/lib", "/lib",
		"/usr/lib64", "/lib64",
		"/usr/local/lib", "/usr/local/bin",
	}
	return dirs
}

func runtimeConfigPaths() []string {
	return []string{
		"/etc/ld.so.cache",
		"/etc/ld.so.conf",
		"/etc/nsswitch.conf",
		"/etc/hosts",
		"/etc/resolv.conf",
		"/etc/gai.conf",
		"/etc/services",
		"/etc/localtime",
		"/etc/fonts/fonts.conf",
		"/etc/ssl/openssl.cnf",
		"/etc/ca-certificates.conf",
	}
}

func runtimeDataPaths() []string {
	return []string{
		"/etc/ld.so.conf.d",
		"/etc/ssl/certs",
		"/etc/pki/tls/certs",
		"/etc/fonts",
		"/usr/share/fonts",
		"/usr/local/share/fonts",
		"/usr/share/fontconfig",
	}
}

// addPathRule adds a PATH_BENEATH rule granting access under path. The path must
// exist (it is a directory the job depends on); a missing path is a real error.
func addPathRule(rulesetFD int, path string, access uint64) error {
	if err := addPathBeneath(rulesetFD, path, access); err != nil {
		return fmt.Errorf("landlock add rule for %q: %w", path, err)
	}
	return nil
}

// addPathRuleOptional adds a PATH_BENEATH rule but tolerates a path that does
// not exist on this host (ENOENT) — used for the runtime library/loader dirs and
// /dev/null, which vary by distro and are belt-and-suspenders, not job inputs.
func addPathRuleOptional(rulesetFD int, path string, access uint64) error {
	err := addPathBeneath(rulesetFD, path, access)
	if err == nil || errors.Is(err, unix.ENOENT) || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return fmt.Errorf("landlock add rule for %q: %w", path, err)
}

// addPathBeneath opens path O_PATH and installs a landlock PATH_BENEATH rule
// granting access beneath it. The access mask must stay within the ruleset's
// handled set and contain only rights valid for the referenced inode type;
// directory-only rights on a file or device node are rejected with EINVAL.
func addPathBeneath(rulesetFD int, path string, access uint64) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	beneath := unix.LandlockPathBeneathAttr{
		Allowed_access: access,
		Parent_fd:      int32(fd),
	}
	return landlockAddRule(rulesetFD, &beneath)
}

// landlockABI returns the landlock ABI version the running kernel supports, or
// a value < 1 when landlock is unavailable. It queries with the documented
// LANDLOCK_CREATE_RULESET_VERSION flag, which returns the version number rather
// than creating a ruleset.
func landlockABI() int {
	r, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, uintptr(unix.LANDLOCK_CREATE_RULESET_VERSION))
	if errno != 0 {
		return -1
	}
	return int(r)
}

// handledAccess is the full set of filesystem access rights the ruleset governs,
// masked to what the queried ABI supports. Everything in this set that is not
// explicitly granted by a rule is denied. Higher ABI versions add bits
// (TRUNCATE in v3, IOCTL_DEV in v5); including a bit the kernel does not know
// makes create_ruleset fail with EINVAL, so the mask is ABI-gated.
func handledAccess(abi int) uint64 {
	a := uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE |
		unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
		unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM)
	if abi >= 2 {
		a |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		a |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 5 {
		a |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	return a
}

// readAccess is the access mask granted on a read-only directory: read files
// and list the directory. Execute and truncate are deliberately not included —
// execute is added separately only for the runtime binary/library dirs, and
// truncate would be a write capability.
func readAccess() uint64 {
	return uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR)
}

// nullDeviceAccess is the minimal mask FFmpeg needs for its /dev/null sink.
// Directory, execute, truncate, rename, and ioctl rights are intentionally not
// granted: the character device is opened and used only for byte I/O.
func nullDeviceAccess() uint64 {
	return uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE)
}

// writeAccessFor is the access mask added for a read-write directory: create and
// write regular files, make/remove the temp and segment files ffmpeg produces,
// and (ABI >= 3) truncate, which the muxers use to finalize files. Directory
// and special-file creation are included because os.CreateTemp-style temp files
// and ffmpeg's atomic rename land here.
func writeAccessFor(abi int) uint64 {
	w := uint64(unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR)
	if abi >= 2 {
		w |= unix.LANDLOCK_ACCESS_FS_REFER // rename across the granted tree
	}
	if abi >= 3 {
		w |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	return w
}

// landlockCreateRuleset wraps the SYS_LANDLOCK_CREATE_RULESET syscall, returning
// the ruleset file descriptor.
func landlockFilesystemRulesetAttr(handled uint64) unix.LandlockRulesetAttr {
	// Keep network, scope and quiet masks at zero. Core grants only filesystem
	// operations through explicit PATH_BENEATH rules; populating any later-added
	// generated field by accident would change that security boundary.
	return unix.LandlockRulesetAttr{Handled_access_fs: handled}
}

func landlockCreateRuleset(attr *unix.LandlockRulesetAttr) (int, error) {
	fd, _, errno := unix.Syscall(
		unix.SYS_LANDLOCK_CREATE_RULESET,
		uintptr(unsafe.Pointer(attr)),
		unsafe.Sizeof(*attr),
		0,
	)
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}

// landlockAddRule wraps the SYS_LANDLOCK_ADD_RULE syscall for a PATH_BENEATH rule.
func landlockAddRule(rulesetFD int, beneath *unix.LandlockPathBeneathAttr) error {
	_, _, errno := unix.Syscall6(
		unix.SYS_LANDLOCK_ADD_RULE,
		uintptr(rulesetFD),
		uintptr(unix.LANDLOCK_RULE_PATH_BENEATH),
		uintptr(unsafe.Pointer(beneath)),
		0, 0, 0,
	)
	if errno != 0 {
		return errno
	}
	return nil
}

// landlockRestrictSelf wraps the SYS_LANDLOCK_RESTRICT_SELF syscall, enforcing
// the ruleset on the calling OS thread (and threads it later creates) from this
// point forward. Other threads stay unconfined, so a caller that execs must hold
// runtime.LockOSThread from before this call through exec.
func landlockRestrictSelf(rulesetFD int) error {
	_, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(rulesetFD), 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
