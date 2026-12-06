//go:build linux

package main

import (
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

func evalNoNetworkFilter(filter []unix.SockFilter, arch, nr uint32) uint32 {
	var acc uint32
	for pc := 0; pc < len(filter); {
		inst := filter[pc]
		switch inst.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			switch inst.K {
			case 0:
				acc = nr
			case 4:
				acc = arch
			default:
				panic("unexpected seccomp_data offset")
			}
			pc++
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K:
			if acc == inst.K {
				pc += 1 + int(inst.Jt)
			} else {
				pc += 1 + int(inst.Jf)
			}
		case unix.BPF_RET | unix.BPF_K:
			return inst.K
		default:
			panic("unexpected BPF instruction")
		}
	}
	panic("seccomp filter fell through without RET")
}

func TestNoNetworkFilterBlocksSocketAndIOUring(t *testing.T) {
	arch, ok := seccompNativeArch[runtime.GOARCH]
	if !ok {
		t.Skipf("no seccomp arch for %s", runtime.GOARCH)
	}
	filter := noNetworkFilter(arch)
	const denyErrno = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)

	denied := []uint32{
		unix.SYS_SOCKET,
		unix.SYS_SOCKETPAIR,
		unix.SYS_IO_URING_SETUP,
	}
	denied = append(denied, noNetworkExtraBlockedSyscalls()...)
	for _, nr := range denied {
		if got := evalNoNetworkFilter(filter, arch, nr); got != denyErrno {
			t.Errorf("syscall %d = %#x, want deny %#x", nr, got, denyErrno)
		}
	}
	if got := evalNoNetworkFilter(filter, arch, unix.SYS_READ); got != unix.SECCOMP_RET_ALLOW {
		t.Errorf("SYS_READ = %#x, want ALLOW %#x", got, unix.SECCOMP_RET_ALLOW)
	}
	if got := evalNoNetworkFilter(filter, arch^1, unix.SYS_READ); got != denyErrno {
		t.Errorf("foreign arch = %#x, want deny %#x", got, denyErrno)
	}
}
