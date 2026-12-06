//go:build linux && !386 && !ppc64le && !s390x

package main

func noNetworkExtraBlockedSyscalls() []uint32 {
	return nil
}
