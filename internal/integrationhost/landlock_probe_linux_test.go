//go:build linux

package integrationhost

import "golang.org/x/sys/unix"

// localInferenceShimEnforceable reports whether this kernel can run the local
// inference shim's landlock profile; the shim refuses to start the child
// otherwise. The query mirrors cmd/beamfall's landlockABI.
func localInferenceShimEnforceable() bool {
	r, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, uintptr(unix.LANDLOCK_CREATE_RULESET_VERSION))
	return errno == 0 && LocalInferenceLandlockEnforceable(int(r))
}
