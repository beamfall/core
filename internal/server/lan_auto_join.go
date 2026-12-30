package server

import (
	"bufio"
	"encoding/hex"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
)

// LAN Viewer auto-join (CORE-2067) enrolls a device with no admin approval,
// so it uses a stricter test of "on the local network" than requestIsLAN:
//
//   - requestIsLAN holds: not relayed, and the resolved client address is
//     private, ULA or link-local. Forwarded headers count only when the
//     declared known-proxies list resolved them to a single address, and a
//     declared proxy that forwarded no address does not count at all.
//   - the Host is one a public website cannot rebind (requestIsRebindSafeLAN, the
//     first-run LAN-claim rule), so a page in a LAN browser cannot enroll its
//     own origin through DNS rebinding.
//   - the client is not loopback and not one of this host's own addresses: a
//     same-host reverse proxy or tunnel that adds no forwarding headers
//     presents such an address for traffic it relays from anywhere.
//   - the client is not this host's default gateway: a router that rewrites
//     the source of port-forwarded internet traffic, or a container runtime
//     that NATs clients to its gateway, presents that address for everyone.
//   - the client sits inside a subnet of one of this host's own interfaces,
//     so a routed or tunnelled private address elsewhere does not count.
type lanAutoJoinEnv struct {
	interfaceAddrs func() ([]net.Addr, error)
	gateways       func() []netip.Addr
}

var defaultLANAutoJoinEnv = lanAutoJoinEnv{
	interfaceAddrs: net.InterfaceAddrs,
	gateways:       defaultGateways,
}

// lanAutoJoinOrigin reports whether r may be auto-approved as a LAN Viewer.
func (s *Server) lanAutoJoinOrigin(r *http.Request) bool {
	env := defaultLANAutoJoinEnv
	if s.lanAutoJoinEnv != nil {
		env = *s.lanAutoJoinEnv
	}
	return env.origin(r)
}

func (env lanAutoJoinEnv) origin(r *http.Request) bool {
	if !requestIsRebindSafeLAN(r) {
		return false
	}
	// A declared proxy that sent no usable forwarded address leaves its own
	// address as the client: that is the proxy, not a LAN device.
	if resolution, ok := ProxyResolutionFromRequest(r); ok && resolution.ViaKnownProxy && !resolution.Trusted {
		return false
	}
	client, ok := remoteIP(r.RemoteAddr)
	if !ok || client.IsLoopback() || client.IsUnspecified() || (!client.IsPrivate() && !client.IsLinkLocalUnicast()) {
		return false
	}
	for _, gateway := range env.gateways() {
		if gateway.Unmap() == client {
			return false
		}
	}
	addrs, err := env.interfaceAddrs()
	if err != nil {
		return false
	}
	onLink := false
	for _, addr := range addrs {
		prefix, ok := interfacePrefix(addr)
		if !ok {
			continue
		}
		if prefix.Addr() == client {
			return false // this host's own address
		}
		if prefix.Addr().IsLoopback() || prefix.Bits() == 0 {
			continue
		}
		if prefix.Contains(client) {
			onLink = true
		}
	}
	return onLink
}

// interfacePrefix converts an interface address to an unmapped prefix.
func interfacePrefix(addr net.Addr) (netip.Prefix, bool) {
	ipNet, ok := addr.(*net.IPNet)
	if !ok || ipNet == nil {
		return netip.Prefix{}, false
	}
	ip, ok := netip.AddrFromSlice(ipNet.IP)
	if !ok {
		return netip.Prefix{}, false
	}
	ip = ip.Unmap()
	ones, bits := ipNet.Mask.Size()
	if bits == 0 {
		return netip.Prefix{}, false
	}
	if ip.Is4() && bits == 128 {
		ones -= 96
	}
	if ones < 0 {
		return netip.Prefix{}, false
	}
	prefix, err := ip.Prefix(ones)
	if err != nil {
		return netip.Prefix{}, false
	}
	// Keep the interface's own address alongside its subnet.
	return netip.PrefixFrom(ip, prefix.Bits()), true
}

// defaultGateways reads this host's default IPv4 and IPv6 gateways from the
// Linux routing tables. Elsewhere it finds none, and the other checks stand.
func defaultGateways() []netip.Addr {
	var out []netip.Addr
	if f, err := os.Open("/proc/net/route"); err == nil {
		out = append(out, parseIPv4DefaultGateways(f)...)
		_ = f.Close()
	}
	if f, err := os.Open("/proc/net/ipv6_route"); err == nil {
		out = append(out, parseIPv6DefaultGateways(f)...)
		_ = f.Close()
	}
	return out
}

func parseIPv4DefaultGateways(f interface{ Read([]byte) (int, error) }) []netip.Addr {
	var out []netip.Addr
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		// Iface Destination Gateway Flags ...; values are little-endian hex.
		if len(fields) < 4 || fields[1] != "00000000" {
			continue
		}
		raw, err := hex.DecodeString(fields[2])
		if err != nil || len(raw) != 4 {
			continue
		}
		addr := netip.AddrFrom4([4]byte{raw[3], raw[2], raw[1], raw[0]})
		if !addr.IsUnspecified() {
			out = append(out, addr)
		}
	}
	return out
}

func parseIPv6DefaultGateways(f interface{ Read([]byte) (int, error) }) []netip.Addr {
	var out []netip.Addr
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		// dest dest_len src src_len next_hop metric refcnt use flags iface
		if len(fields) < 5 || fields[1] != "00" || strings.Trim(fields[0], "0") != "" {
			continue
		}
		raw, err := hex.DecodeString(fields[4])
		if err != nil || len(raw) != 16 {
			continue
		}
		addr := netip.AddrFrom16([16]byte(raw))
		if !addr.IsUnspecified() {
			out = append(out, addr)
		}
	}
	return out
}
