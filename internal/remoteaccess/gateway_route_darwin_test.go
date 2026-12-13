//go:build darwin

package remoteaccess

import (
	"net/netip"
	"syscall"
	"testing"

	"golang.org/x/net/route"
)

func routeMsg(flags int, dst, gw, mask [4]byte) *route.RouteMessage {
	return &route.RouteMessage{
		Flags: flags,
		Addrs: []route.Addr{
			syscall.RTAX_DST:     &route.Inet4Addr{IP: dst},
			syscall.RTAX_GATEWAY: &route.Inet4Addr{IP: gw},
			syscall.RTAX_NETMASK: &route.Inet4Addr{IP: mask},
		},
	}
}

func TestDefaultGatewayFromRoutesNotNetworkPlusOne(t *testing.T) {
	up := syscall.RTF_UP | syscall.RTF_GATEWAY
	msgs := []route.Message{
		routeMsg(up, [4]byte{10, 0, 0, 0}, [4]byte{10, 0, 0, 1}, [4]byte{255, 255, 255, 0}),
		routeMsg(syscall.RTF_UP, [4]byte{}, [4]byte{192, 168, 1, 1}, [4]byte{}),
		routeMsg(up, [4]byte{}, [4]byte{192, 168, 1, 254}, [4]byte{}),
	}
	got, ok := defaultGatewayFromRoutes(msgs)
	if !ok || got != netip.MustParseAddr("192.168.1.254") {
		t.Fatalf("got %v %v, want 192.168.1.254", got, ok)
	}
	if _, ok := defaultGatewayFromRoutes(msgs[:2]); ok {
		t.Fatal("non-default or non-gateway routes must not match")
	}
}
