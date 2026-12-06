//go:build linux && (386 || ppc64le || s390x)

package main

import "golang.org/x/sys/unix"

func noNetworkExtraBlockedSyscalls() []uint32 {
	return []uint32{unix.SYS_SOCKETCALL}
}
