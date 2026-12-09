//go:build !linux && !darwin

package encderiv

import "net/netip"

// checkPeer accepts every loopback peer off Linux and macOS. The token, the
// loopback bind and the transcoder's sandbox still apply.
func checkPeer(netip.AddrPort, netip.AddrPort) error { return nil }
