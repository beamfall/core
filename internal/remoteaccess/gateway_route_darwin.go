//go:build darwin

package remoteaccess

import (
	"net/netip"
	"syscall"

	"golang.org/x/net/route"
)

// platformDefaultGateway reads the IPv4 default route from the routing socket.
func platformDefaultGateway() (netip.Addr, bool) {
	rib, err := route.FetchRIB(syscall.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return netip.Addr{}, false
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, rib)
	if err != nil {
		return netip.Addr{}, false
	}
	return defaultGatewayFromRoutes(msgs)
}

// defaultGatewayFromRoutes picks the first gatewayed IPv4 route whose
// destination and netmask are 0.0.0.0.
func defaultGatewayFromRoutes(msgs []route.Message) (netip.Addr, bool) {
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok || rm.Flags&syscall.RTF_GATEWAY == 0 || rm.Flags&syscall.RTF_UP == 0 || len(rm.Addrs) <= syscall.RTAX_NETMASK {
			continue
		}
		dst, ok := rm.Addrs[syscall.RTAX_DST].(*route.Inet4Addr)
		if !ok || dst.IP != [4]byte{} {
			continue
		}
		if mask, ok := rm.Addrs[syscall.RTAX_NETMASK].(*route.Inet4Addr); ok && mask.IP != [4]byte{} {
			continue
		}
		gw, ok := rm.Addrs[syscall.RTAX_GATEWAY].(*route.Inet4Addr)
		if !ok {
			continue
		}
		addr := netip.AddrFrom4(gw.IP)
		if addr.IsUnspecified() {
			continue
		}
		return addr, true
	}
	return netip.Addr{}, false
}
