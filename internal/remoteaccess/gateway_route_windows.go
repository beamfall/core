//go:build windows

package remoteaccess

import (
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// platformDefaultGateway returns the first IPv4 gateway of an up adapter.
func platformDefaultGateway() (netip.Addr, bool) {
	const flags = windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER
	size := uint32(15 * 1024)
	buf := make([]byte, size)
	for range 3 {
		err := windows.GetAdaptersAddresses(windows.AF_INET, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return netip.Addr{}, false
		}
		buf = make([]byte, size)
	}
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		if aa.OperStatus != windows.IfOperStatusUp || aa.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			continue
		}
		for gw := aa.FirstGatewayAddress; gw != nil; gw = gw.Next {
			if ip, ok := netip.AddrFromSlice(gw.Address.IP()); ok && ip.Unmap().Is4() && !ip.IsUnspecified() {
				return ip.Unmap(), true
			}
		}
	}
	return netip.Addr{}, false
}
