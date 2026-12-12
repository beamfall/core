//go:build !darwin && !windows

package remoteaccess

import "net/netip"

// platformDefaultGateway has no lookup here: Linux reads /proc/net/route in
// natPMPCandidates, and other platforms fall back to the interface guess.
func platformDefaultGateway() (netip.Addr, bool) { return netip.Addr{}, false }
