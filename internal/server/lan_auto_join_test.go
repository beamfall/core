package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/store"
)

// fakeLANEnv is a host on 192.168.1.10/24 and fd00:1::10/64 whose default
// gateway is 192.168.1.1.
func fakeLANEnv() *lanAutoJoinEnv {
	return &lanAutoJoinEnv{
		interfaceAddrs: func() ([]net.Addr, error) {
			return []net.Addr{
				&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
				&net.IPNet{IP: net.ParseIP("192.168.1.10").To4(), Mask: net.CIDRMask(24, 32)},
				&net.IPNet{IP: net.ParseIP("192.168.1.10"), Mask: net.CIDRMask(120, 128)}, // 16-byte form
				&net.IPNet{IP: net.ParseIP("fd00:1::10"), Mask: net.CIDRMask(64, 128)},
				&net.IPNet{IP: net.ParseIP("fe80::10"), Mask: net.CIDRMask(64, 128)},
			}, nil
		},
		gateways: func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("192.168.1.1")} },
	}
}

func TestLANAutoJoinOrigin(t *testing.T) {
	t.Parallel()
	env := *fakeLANEnv()
	cases := []struct {
		name   string
		remote string
		host   string
		header map[string]string
		relay  bool
		want   bool
	}{
		{name: "LAN peer by IP literal", remote: "192.168.1.40:5000", host: "192.168.1.10:8096", want: true},
		{name: "LAN peer by .local name", remote: "192.168.1.40:5000", host: "beamfall.local", want: true},
		{name: "ULA peer on link", remote: "[fd00:1::40]:5000", host: "[fd00:1::10]:8096", want: true},
		{name: "link-local peer", remote: "[fe80::40%en0]:5000", host: "[fe80::10]:8096", want: true},
		{name: "IPv4-mapped LAN peer", remote: "[::ffff:192.168.1.40]:5000", host: "192.168.1.10", want: true},
		{name: "IPv4-mapped loopback", remote: "[::ffff:127.0.0.1]:5000", host: "192.168.1.10", want: false},
		{name: "loopback, as a same-host proxy presents", remote: "127.0.0.1:5000", host: "localhost", want: false},
		{name: "IPv6 loopback", remote: "[::1]:5000", host: "localhost", want: false},
		{name: "this host's own address", remote: "192.168.1.10:5000", host: "192.168.1.10", want: false},
		{name: "default gateway, as port-forward NAT presents", remote: "192.168.1.1:5000", host: "192.168.1.10", want: false},
		{name: "private but not on a local subnet", remote: "10.9.9.9:5000", host: "192.168.1.10", want: false},
		{name: "public peer", remote: "203.0.113.9:5000", host: "192.168.1.10", want: false},
		{name: "rebindable host name", remote: "192.168.1.40:5000", host: "evil.example.com", want: false},
		{name: "spoofed X-Forwarded-For", remote: "192.168.1.40:5000", host: "192.168.1.10", header: map[string]string{"X-Forwarded-For": "192.168.1.41"}, want: false},
		{name: "spoofed Forwarded", remote: "192.168.1.40:5000", host: "192.168.1.10", header: map[string]string{"Forwarded": "for=192.168.1.41"}, want: false},
		{name: "relay", remote: "192.168.1.40:5000", host: "192.168.1.10", relay: true, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/pairing-requests", nil)
			r.RemoteAddr = tc.remote
			r.Host = tc.host
			for k, v := range tc.header {
				r.Header.Set(k, v)
			}
			if tc.relay {
				r = r.WithContext(ContextWithRelayedRequest(r.Context()))
			}
			if got := env.origin(r); got != tc.want {
				t.Fatalf("origin = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseDefaultGateways(t *testing.T) {
	t.Parallel()
	v4 := "Iface\tDestination\tGateway\tFlags\nen0\t00000000\t0101A8C0\t0003\nen0\t0001A8C0\t00000000\t0001\n"
	if got := parseIPv4DefaultGateways(strings.NewReader(v4)); len(got) != 1 || got[0] != netip.MustParseAddr("192.168.1.1") {
		t.Fatalf("IPv4 gateways = %v", got)
	}
	v6 := "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003 en0\n" +
		"fd000001000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001 en0\n"
	if got := parseIPv6DefaultGateways(strings.NewReader(v6)); len(got) != 1 || got[0] != netip.MustParseAddr("fe80::1") {
		t.Fatalf("IPv6 gateways = %v", got)
	}
}

// TestDevicePairingLANViewerAutoJoinOverHTTP runs the setting end to end: a
// LAN Viewer needs approval until opt-in, while a spoofed forwarded address
// and a manager request wait for an admin.
func TestDevicePairingLANViewerAutoJoinOverHTTP(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	srv.lanAutoJoinEnv = fakeLANEnv()
	ctx := context.Background()
	if err := st.SetProfileOwner(ctx, "profile-default"); err != nil {
		t.Fatal(err)
	}
	enabled := true
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{RemoteEnrollmentEnabled: &enabled}, time.Unix(0, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	from := func(remote string, header map[string]string) func(*http.Request) {
		return func(r *http.Request) {
			r.RemoteAddr = remote
			r.Host = "192.168.1.10:8096"
			for k, v := range header {
				r.Header.Set(k, v)
			}
		}
	}
	try := func(name, body string, authorize func(*http.Request)) pairing.DevicePollResponse {
		t.Helper()
		rec := devicePairingCall(t, srv, http.MethodPost, "/api/pairing-requests", body, authorize)
		wantDevicePairingStatus(t, rec, http.StatusCreated, name+" request")
		req := decodeDevicePairing[pairing.DeviceRequestResponse](t, rec)
		poll := devicePairingCall(t, srv, http.MethodPost, "/api/pairing-requests/poll", secretBody(req.RequestSecret), authorize)
		wantDevicePairingStatus(t, poll, http.StatusOK, name+" poll")
		return decodeDevicePairing[pairing.DevicePollResponse](t, poll)
	}

	pending := try("default", `{"deviceName":"New TV"}`, from("192.168.1.40:5000", nil))
	if pending.Status != pairing.DeviceRequestPending || pending.Enrollment != nil {
		t.Fatal("unconfigured LAN Viewer must wait for approval without credentials")
	}
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{LANViewerAutoJoin: &enabled}, time.Unix(1, 0).UTC()); err != nil {
		t.Fatal(err)
	}

	lan := try("LAN viewer", `{"deviceName":"Kitchen TV"}`, from("192.168.1.40:5000", nil))
	if lan.Status != pairing.DeviceRequestApproved || lan.Enrollment == nil || lan.Enrollment.DeviceRole != string(store.DeviceRoleViewer) {
		t.Fatalf("LAN viewer = %+v; want a Viewer enrollment", lan)
	}
	spoofed := try("spoofed", `{"deviceName":"Spoofed TV"}`, from("198.51.100.7:5000", map[string]string{"X-Forwarded-For": "192.168.1.41"}))
	if spoofed.Status != pairing.DeviceRequestPending || spoofed.Enrollment != nil {
		t.Fatalf("spoofed X-Forwarded-For = %+v; want pending", spoofed)
	}
	spoofedOnLAN := try("spoofed on LAN", `{"deviceName":"Spoofed LAN TV"}`, from("192.168.1.42:5000", map[string]string{"X-Forwarded-For": "192.168.1.43"}))
	if spoofedOnLAN.Status != pairing.DeviceRequestPending || spoofedOnLAN.Enrollment != nil {
		t.Fatalf("LAN peer sending X-Forwarded-For = %+v; want pending", spoofedOnLAN)
	}
	manager := try("manager", `{"deviceName":"Office Mac","requestedRole":"manager"}`, from("192.168.1.44:5000", nil))
	if manager.Status != pairing.DeviceRequestPending || manager.Enrollment != nil {
		t.Fatalf("manager request = %+v; want pending", manager)
	}
	// A declared proxy that forwards no client address is not a LAN device,
	// even though its own address is on a local subnet.
	proxies, err := ParseKnownProxies("192.168.1.0/24", false)
	if err != nil {
		t.Fatal(err)
	}
	srv.knownProxies = proxies
	bareProxy := try("declared proxy without X-Forwarded-For", `{"deviceName":"Proxied TV"}`, from("192.168.1.50:5000", nil))
	if bareProxy.Status != pairing.DeviceRequestPending || bareProxy.Enrollment != nil {
		t.Fatalf("declared proxy without a forwarded address = %+v; want pending", bareProxy)
	}
	publicViaProxy := try("public client via declared proxy", `{"deviceName":"Hotel TV"}`, from("192.168.1.50:5001", map[string]string{"X-Forwarded-For": "198.51.100.20"}))
	if publicViaProxy.Status != pairing.DeviceRequestPending || publicViaProxy.Enrollment != nil {
		t.Fatalf("public client via declared proxy = %+v; want pending", publicViaProxy)
	}
	lanViaProxy := try("LAN client via declared proxy", `{"deviceName":"Den TV"}`, from("192.168.1.50:5002", map[string]string{"X-Forwarded-For": "192.168.1.60"}))
	if lanViaProxy.Status != pairing.DeviceRequestApproved || lanViaProxy.Enrollment == nil {
		t.Fatalf("LAN client via declared proxy = %+v; want a Viewer enrollment", lanViaProxy)
	}
	srv.knownProxies = nil

	remote := try("remote", `{"deviceName":"Hotel TV"}`, from("203.0.113.9:5000", nil))
	if remote.Status != pairing.DeviceRequestPending || remote.Enrollment != nil {
		t.Fatalf("remote request = %+v; want pending", remote)
	}
}
