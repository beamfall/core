package updatecheck

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
)

// vetURL enforces the ADR-0012 §9 pre-dial rules: https only, no literal IP
// hosts. The test-only insecure-loopback gate admits loopback literals (any
// scheme) so httptest servers are reachable.
func (s *Service) vetURL(u *url.URL) error {
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("updatecheck: refused URL without a host")
	}
	ip := net.ParseIP(host)
	if s.insecureLoopback && ip != nil && ip.IsLoopback() {
		return nil // TESTS ONLY (WithInsecureLoopback)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("updatecheck: refused scheme %q — the version check requires https", u.Scheme)
	}
	if ip != nil {
		return fmt.Errorf("updatecheck: refused literal IP host %q — the version check requires hostnames", host)
	}
	return nil
}

// controlDial is the net.Dialer Control hook: it sees the concrete IP the
// socket is about to connect to (after DNS resolution), so a hostname that
// resolves — or later re-resolves — to a private address is refused here
// regardless of what vetURL saw. This is the DNS-rebinding defence.
func (s *Service) controlDial(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("updatecheck: refused dial to unparseable address %q", address)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("updatecheck: refused dial to non-IP address %q", host)
	}
	if s.insecureLoopback && ip.IsLoopback() {
		return nil // TESTS ONLY (WithInsecureLoopback)
	}
	if !isPublicIP(ip) {
		return fmt.Errorf("updatecheck: refused dial to non-public address %q", ip)
	}
	return nil
}

var nonPublicPrefixes = func() []netip.Prefix {
	raw := []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
		"169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.31.196.0/24", "192.52.193.0/24", "192.88.99.0/24", "192.168.0.0/16",
		"192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
		"224.0.0.0/4", "240.0.0.0/4",
		"::/96", "::/128", "::1/128", "::ffff:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48",
		"100::/64", "100:0:0:1::/64", "2001::/23", "2001:db8::/32", "2002::/16",
		"2620:4f:8000::/48", "3fff::/20", "5f00::/16", "fc00::/7", "fd00:ec2::/32",
		"fe80::/10", "fec0::/10", "ff00::/8",
	}
	prefixes := make([]netip.Prefix, len(raw))
	for i, s := range raw {
		prefixes[i] = netip.MustParsePrefix(s)
	}
	return prefixes
}()

// isPublicIP rejects loopback, RFC 1918/ULA private, link-local (including
// 169.254.169.254 and fd00:ec2::/32 cloud IMDS), multicast, unspecified, and
// canonical IANA special-purpose blocks for both IPv4 and IPv6.
func isPublicIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.WithZone("").Unmap()
	if !addr.IsGlobalUnicast() {
		return false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// checkRedirect pins redirects to the original host (ADR-0012 §9: no
// cross-host redirect following) and re-vets every hop.
func (s *Service) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return fmt.Errorf("updatecheck: refused after %d redirects", maxRedirects)
	}
	if req.URL.Hostname() != via[0].URL.Hostname() {
		return fmt.Errorf("updatecheck: refused cross-host redirect from %q to %q", via[0].URL.Hostname(), req.URL.Hostname())
	}
	return s.vetURL(req.URL)
}
