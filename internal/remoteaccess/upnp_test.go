package remoteaccess

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// roundTripFunc serves HTTP in memory; no socket is opened.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func httpReply(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"text/xml"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

const testIGDDescription = `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
 <device>
  <deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:1</deviceType>
  <deviceList><device>
   <deviceType>urn:schemas-upnp-org:device:WANDevice:1</deviceType>
   <deviceList><device>
    <deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:1</deviceType>
    <serviceList>
     <service>
      <serviceType>urn:schemas-upnp-org:service:WANPPPConnection:1</serviceType>
      <controlURL>/ctl/PPPConn</controlURL>
     </service>
     <service>
      <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
      <controlURL>/ctl/IPConn</controlURL>
     </service>
    </serviceList>
   </device></deviceList>
  </device></deviceList>
 </device>
</root>`

func soapFault(code int, desc string) string {
	return `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail><UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>` +
		strconv.Itoa(code) + `</errorCode><errorDescription>` + desc + `</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`
}

type soapCall struct {
	action string
	body   string
	url    string
}

// fakeIGD is an in-memory UPnP gateway behind a RoundTripper.
type fakeIGD struct {
	mu    sync.Mutex
	calls []soapCall
	reply func(action string, n int) *http.Response
}

func (f *fakeIGD) transport(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet {
		if r.URL.String() != "http://192.168.1.1:5000/rootDesc.xml" {
			return httpReply(http.StatusNotFound, ""), nil
		}
		return httpReply(http.StatusOK, testIGDDescription), nil
	}
	raw, _ := io.ReadAll(r.Body)
	soapAction := r.Header.Get("SOAPAction")
	action := soapAction[strings.LastIndex(soapAction, "#")+1 : len(soapAction)-1]
	f.mu.Lock()
	f.calls = append(f.calls, soapCall{action: action, body: string(raw), url: r.URL.String()})
	n := 0
	for _, c := range f.calls {
		if c.action == action {
			n++
		}
	}
	f.mu.Unlock()
	if f.reply != nil {
		if resp := f.reply(action, n); resp != nil {
			return resp, nil
		}
	}
	if action == "GetExternalIPAddress" {
		return httpReply(http.StatusOK, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetExternalIPAddressResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"><NewExternalIPAddress>203.0.113.7</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`), nil
	}
	return httpReply(http.StatusOK, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body/></s:Envelope>`), nil
}

func (f *fakeIGD) discoverer(locations ...string) *upnpDiscoverer {
	hits := make([]ssdpHit, len(locations))
	for i, loc := range locations {
		hit := ssdpHit{location: loc}
		if u, err := url.Parse(strings.TrimSpace(loc)); err == nil {
			if addr, aerr := netip.ParseAddr(u.Hostname()); aerr == nil {
				hit.responder = addr.Unmap()
			}
		}
		hits[i] = hit
	}
	return &upnpDiscoverer{
		search: func(context.Context) ([]ssdpHit, error) { return hits, nil },
		client: &http.Client{Transport: roundTripFunc(f.transport)},
		localIP: func(context.Context, string) (netip.Addr, error) {
			return netip.MustParseAddr("192.168.1.20"), nil
		},
		defaultGateway: func() (netip.Addr, bool) {
			return netip.MustParseAddr("192.168.1.1"), true
		},
	}
}

func discoverFakeIGD(t *testing.T, f *fakeIGD) *upnpGateway {
	t.Helper()
	gw, err := f.discoverer("http://192.168.1.1:5000/rootDesc.xml").Discover(context.Background())
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	return gw.(*upnpGateway)
}

func TestUPnPDiscoverPrefersWANIPConnection(t *testing.T) {
	gw := discoverFakeIGD(t, &fakeIGD{})
	if gw.controlURL != "http://192.168.1.1:5000/ctl/IPConn" {
		t.Fatalf("controlURL = %q", gw.controlURL)
	}
	if gw.serviceType != "urn:schemas-upnp-org:service:WANIPConnection:1" || gw.Protocol() != PortMapProtocolUPnP {
		t.Fatalf("service = %q", gw.serviceType)
	}
}

func TestUPnPAddMapping(t *testing.T) {
	f := &fakeIGD{}
	gw := discoverFakeIGD(t, f)
	ext, lease, err := gw.AddMapping(context.Background(), 8443, 8443, 2*time.Hour)
	if err != nil || ext != 8443 || lease != 2*time.Hour {
		t.Fatalf("AddMapping = %d %v %v", ext, lease, err)
	}
	call := f.calls[0]
	for _, want := range []string{
		"<NewExternalPort>8443</NewExternalPort>",
		"<NewProtocol>TCP</NewProtocol>",
		"<NewInternalPort>8443</NewInternalPort>",
		"<NewInternalClient>192.168.1.20</NewInternalClient>",
		"<NewLeaseDuration>7200</NewLeaseDuration>",
	} {
		if !strings.Contains(call.body, want) {
			t.Fatalf("AddPortMapping body lacks %s:\n%s", want, call.body)
		}
	}
	if call.action != "AddPortMapping" || call.url != "http://192.168.1.1:5000/ctl/IPConn" {
		t.Fatalf("call = %+v", call)
	}
}

func TestUPnPFallsBackToPermanentLease(t *testing.T) {
	f := &fakeIGD{reply: func(action string, n int) *http.Response {
		if action == "AddPortMapping" && n == 1 {
			return httpReply(http.StatusInternalServerError, soapFault(725, "OnlyPermanentLeasesSupported"))
		}
		return nil
	}}
	gw := discoverFakeIGD(t, f)
	_, lease, err := gw.AddMapping(context.Background(), 8443, 8443, 2*time.Hour)
	if err != nil || lease != 0 {
		t.Fatalf("lease = %v err = %v, want permanent", lease, err)
	}
	if !strings.Contains(f.calls[1].body, "<NewLeaseDuration>0</NewLeaseDuration>") {
		t.Fatalf("retry body = %s", f.calls[1].body)
	}
}

func TestUPnPRefusal(t *testing.T) {
	f := &fakeIGD{reply: func(action string, _ int) *http.Response {
		if action == "AddPortMapping" {
			return httpReply(http.StatusInternalServerError, soapFault(718, "ConflictInMappingEntry"))
		}
		return nil
	}}
	gw := discoverFakeIGD(t, f)
	_, _, err := gw.AddMapping(context.Background(), 8443, 8443, time.Hour)
	var refused *GatewayRefusedError
	if !errors.As(err, &refused) || refused.Code != 718 || refused.Reason != "ConflictInMappingEntry" {
		t.Fatalf("err = %v, want refusal 718", err)
	}
}

func TestUPnPExternalAddressAndDelete(t *testing.T) {
	f := &fakeIGD{}
	gw := discoverFakeIGD(t, f)
	addr, err := gw.ExternalAddress(context.Background())
	if err != nil || addr != netip.MustParseAddr("203.0.113.7") {
		t.Fatalf("addr = %v err = %v", addr, err)
	}
	if err := gw.DeleteMapping(context.Background(), 8443, 8443); err != nil {
		t.Fatalf("DeleteMapping: %v", err)
	}
	last := f.calls[len(f.calls)-1]
	if last.action != "DeletePortMapping" || !strings.Contains(last.body, "<NewExternalPort>8443</NewExternalPort>") {
		t.Fatalf("delete call = %+v", last)
	}
}

func TestUPnPRejectsNonLANLocations(t *testing.T) {
	f := &fakeIGD{}
	for _, loc := range []string{
		"http://203.0.113.9/rootDesc.xml",
		"https://192.168.1.1/rootDesc.xml",
		"http://router.example.test/rootDesc.xml",
		"http://169.254.169.254/latest/meta-data/",
		"http://[fe80::1]/rootDesc.xml",
		"http://[fd00:ec2::254]/rootDesc.xml",
		(&url.URL{Scheme: "http", User: url.UserPassword("user", "pass"), Host: "192.168.1.1:5000", Path: "/rootDesc.xml"}).String(),
	} {
		if _, err := f.discoverer(loc).Discover(context.Background()); err == nil {
			t.Fatalf("accepted location %q", loc)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("made SOAP calls: %+v", f.calls)
	}
}

func TestSSDPLocation(t *testing.T) {
	resp := "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=120\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\nLocation: http://192.168.1.1:5000/rootDesc.xml\r\n\r\n"
	if got := ssdpLocation([]byte(resp)); got != "http://192.168.1.1:5000/rootDesc.xml" {
		t.Fatalf("location = %q", got)
	}
	other := "HTTP/1.1 200 OK\r\nST: urn:schemas-upnp-org:device:MediaRenderer:1\r\nLOCATION: http://192.168.1.30/desc.xml\r\n\r\n"
	if got := ssdpLocation([]byte(other)); got != "" {
		t.Fatalf("non-IGD location = %q", got)
	}
}

func TestParseProcNetRoute(t *testing.T) {
	raw := "Iface\tDestination\tGateway \tFlags\n" +
		"eth0\t0001A8C0\t00000000\t0001\n" +
		"eth0\t00000000\t0101A8C0\t0003\n"
	gw, ok := parseProcNetRoute(raw)
	if !ok || gw != netip.MustParseAddr("192.168.1.1") {
		t.Fatalf("gateway = %v %v", gw, ok)
	}
}

type stubGateway struct {
	fakeGateway
	addrErr error
}

func (s *stubGateway) ExternalAddress(context.Context) (netip.Addr, error) {
	return s.external, s.addrErr
}

func TestDiscovererFallsBackToNATPMP(t *testing.T) {
	silent := &stubGateway{addrErr: ErrNoGateway}
	answering := &stubGateway{fakeGateway: fakeGateway{protocol: PortMapProtocolNATPMP}}
	byAddr := map[netip.Addr]Gateway{
		netip.MustParseAddr("10.0.0.1"):    silent,
		netip.MustParseAddr("192.168.1.1"): answering,
	}
	d := &portMapDiscoverer{
		upnp: &fakeDiscoverer{err: ErrNoGateway},
		candidates: func() []netip.Addr {
			return []netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("192.168.1.1")}
		},
		natpmp: func(a netip.Addr) Gateway { return byAddr[a] },
	}
	gw, err := d.Discover(context.Background())
	if err != nil || gw != answering {
		t.Fatalf("Discover = %v, %v", gw, err)
	}

	d.candidates = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("10.0.0.1")} }
	if _, err := d.Discover(context.Background()); !errors.Is(err, ErrNoGateway) {
		t.Fatalf("err = %v, want ErrNoGateway", err)
	}
}

func TestDiscovererPrefersUPnP(t *testing.T) {
	upnp := &fakeGateway{protocol: PortMapProtocolUPnP}
	d := &portMapDiscoverer{
		upnp:       &fakeDiscoverer{gw: upnp},
		candidates: func() []netip.Addr { t.Fatal("NAT-PMP probed although UPnP answered"); return nil },
	}
	if gw, err := d.Discover(context.Background()); err != nil || gw != upnp {
		t.Fatalf("Discover = %v, %v", gw, err)
	}
}

// io:egress-upnp-igd-control
// TestUPnPProductionClientJourney drives the production IGD client, with its
// timeout and redirect refusal intact and only its transport swapped for the
// in-memory gateway, through discovery, a mapping, the WAN address and a
// delete, then checks that a redirecting description is not followed.
func TestUPnPProductionClientJourney(t *testing.T) {
	const location = "http://192.168.1.1:5000/rootDesc.xml"
	ctx := context.Background()
	f := &fakeIGD{}
	d := newUPnPDiscoverer()
	if d.client.Timeout != upnpRequestBudget || d.client.CheckRedirect == nil {
		t.Fatalf("production client: timeout %v, redirect policy set %v", d.client.Timeout, d.client.CheckRedirect != nil)
	}
	d.client.Transport = roundTripFunc(f.transport)
	d.search = func(context.Context) ([]ssdpHit, error) {
		return []ssdpHit{{location: location, responder: netip.MustParseAddr("192.168.1.1")}}, nil
	}
	d.localIP = func(context.Context, string) (netip.Addr, error) { return netip.MustParseAddr("192.168.1.20"), nil }
	d.defaultGateway = func() (netip.Addr, bool) { return netip.MustParseAddr("192.168.1.1"), true }

	gw, err := d.Discover(ctx)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if ext, lease, err := gw.AddMapping(ctx, 8443, 8443, time.Hour); err != nil || ext != 8443 || lease != time.Hour {
		t.Fatalf("AddMapping = %d %v %v", ext, lease, err)
	}
	if addr, err := gw.ExternalAddress(ctx); err != nil || addr != netip.MustParseAddr("203.0.113.7") {
		t.Fatalf("ExternalAddress = %v %v", addr, err)
	}
	if err := gw.DeleteMapping(ctx, 8443, 8443); err != nil {
		t.Fatalf("DeleteMapping: %v", err)
	}
	var actions []string
	for _, c := range f.calls {
		if c.url != "http://192.168.1.1:5000/ctl/IPConn" {
			t.Fatalf("SOAP call %s went to %s", c.action, c.url)
		}
		actions = append(actions, c.action)
	}
	if got := strings.Join(actions, ","); got != "AddPortMapping,GetExternalIPAddress,DeletePortMapping" {
		t.Fatalf("SOAP actions = %s", got)
	}

	var offLAN int
	redirecting := newUPnPDiscoverer()
	redirecting.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "192.168.1.1" {
			offLAN++
			return httpReply(http.StatusOK, testIGDDescription), nil
		}
		resp := httpReply(http.StatusFound, "")
		resp.Header.Set("Location", "http://203.0.113.9/rootDesc.xml")
		return resp, nil
	})
	redirecting.search = d.search
	redirecting.localIP = d.localIP
	redirecting.defaultGateway = d.defaultGateway
	if _, err := redirecting.Discover(ctx); err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("Discover through a redirect = %v, want the 302 refused", err)
	}
	if offLAN != 0 {
		t.Fatalf("the client followed a redirect off the LAN %d time(s)", offLAN)
	}
}

func TestUPnPPinsResponderAndGateway(t *testing.T) {
	ctx := context.Background()
	f := &fakeIGD{}

	// Responder IP mismatch with LOCATION host must be rejected.
	d := f.discoverer("http://192.168.1.1:5000/rootDesc.xml")
	d.search = func(context.Context) ([]ssdpHit, error) {
		return []ssdpHit{{location: "http://192.168.1.1:5000/rootDesc.xml", responder: netip.MustParseAddr("192.168.1.99")}}, nil
	}
	if _, err := d.Discover(ctx); err == nil || !strings.Contains(err.Error(), "does not match SSDP responder") {
		t.Fatalf("expected responder mismatch error, got %v", err)
	}

	// Responder IP mismatch with default gateway must be rejected.
	d.search = func(context.Context) ([]ssdpHit, error) {
		return []ssdpHit{{location: "http://192.168.1.1:5000/rootDesc.xml", responder: netip.MustParseAddr("192.168.1.1")}}, nil
	}
	d.defaultGateway = func() (netip.Addr, bool) { return netip.MustParseAddr("192.168.1.254"), true }
	if _, err := d.Discover(ctx); err == nil || !strings.Contains(err.Error(), "does not match default gateway") {
		t.Fatalf("expected gateway mismatch error, got %v", err)
	}

	// controlURL pointing to a different IP (e.g., via URLBase) must be rejected.
	d.defaultGateway = func() (netip.Addr, bool) { return netip.MustParseAddr("192.168.1.1"), true }
	d.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return httpReply(http.StatusOK, `<?xml version="1.0"?><root><URLBase>http://192.168.1.50:5000</URLBase><device><deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:1</deviceType><serviceList><service><serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType><controlURL>/ctl/IPConn</controlURL></service></serviceList></device></root>`), nil
	})}
	if _, err := d.Discover(ctx); err == nil || !strings.Contains(err.Error(), "does not match pinned responder") {
		t.Fatalf("expected controlURL pin mismatch error, got %v", err)
	}

	// Production transport must disable proxy and enforce pinned IP in DialContext.
	prod := newUPnPDiscoverer()
	tr, ok := prod.client.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil || tr.DialContext == nil {
		t.Fatalf("production UPnP transport must be *http.Transport with Proxy=nil and DialContext set")
	}
	pinnedCtx := context.WithValue(ctx, upnpPinnedIPKey{}, netip.MustParseAddr("192.168.1.1"))
	if _, err := tr.DialContext(pinnedCtx, "tcp", "192.168.1.2:5000"); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("expected DialContext to refuse unpinned IP, got %v", err)
	}
	if _, err := tr.DialContext(ctx, "tcp", "169.254.169.254:80"); err == nil || !strings.Contains(err.Error(), "non-private") {
		t.Fatalf("expected DialContext to refuse link-local IP, got %v", err)
	}
	if _, err := tr.DialContext(ctx, "tcp", "[fd00:ec2::254]:80"); err == nil || !strings.Contains(err.Error(), "non-private") {
		t.Fatalf("expected DialContext to refuse AWS IPv6 IMDS, got %v", err)
	}

	// Missing responder IP must fail closed.
	d.search = func(context.Context) ([]ssdpHit, error) {
		return []ssdpHit{{location: "http://192.168.1.1:5000/rootDesc.xml"}}, nil
	}
	if _, err := d.Discover(ctx); err == nil || !strings.Contains(err.Error(), "missing responder") {
		t.Fatalf("expected missing responder error, got %v", err)
	}

	// Missing/unknown default gateway must fail closed.
	d.search = func(context.Context) ([]ssdpHit, error) {
		return []ssdpHit{{location: "http://192.168.1.1:5000/rootDesc.xml", responder: netip.MustParseAddr("192.168.1.1")}}, nil
	}
	d.defaultGateway = func() (netip.Addr, bool) { return netip.Addr{}, false }
	if _, err := d.Discover(ctx); err == nil || !strings.Contains(err.Error(), "default gateway unavailable") {
		t.Fatalf("expected default gateway unavailable error, got %v", err)
	}
	d.defaultGateway = nil
	if _, err := d.Discover(ctx); err == nil || !strings.Contains(err.Error(), "default gateway unavailable") {
		t.Fatalf("expected nil defaultGateway error, got %v", err)
	}
}
