package plugin_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/causation"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// operatorState is the mutable operator-owned side of the outbound boundary:
// the declared-outbound grant approval and the per-origin approval policy. It
// serves both the Host's grant source and the proxy's policy source, so the
// test drives the same two opt-ins an operator flips in the Console.
type operatorState struct {
	mu            sync.Mutex
	grantApproved bool
	policy        plugin.OutboundPolicy
}

func (s *operatorState) Grants(_ context.Context, pluginID string) ([]integrationhost.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []integrationhost.Grant{{PluginID: pluginID, Kind: integrationhost.PermDeclaredOutbound, Approved: s.grantApproved}}, nil
}

func (s *operatorState) DeclaredPermissions(context.Context, string) ([]string, error) {
	return []string{integrationhost.PermDeclaredOutbound}, nil
}

func (s *operatorState) OutboundPolicy(_ context.Context, pluginID string) (plugin.OutboundPolicy, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.policy, string(s.policy.PluginID) == pluginID, nil
}

func (s *operatorState) IsPublicRoutableIP(ip net.IP) bool { return scrape.IsPublicRoutableIP(ip) }

func (s *operatorState) update(t *testing.T, change func(plugin.OutboundPolicy) (plugin.OutboundPolicy, error)) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := change(s.policy)
	if err != nil {
		t.Fatal(err)
	}
	s.policy = next
}

type countingAudit struct{ rows atomic.Int32 }

func (a *countingAudit) AppendActivity(context.Context, store.ActivityEntry) error {
	a.rows.Add(1)
	return nil
}

// TestOutboundEndpointUnreachableWithoutOperatorOptIn is the GCR-008-B
// integration test: a real Host API and the production hardened proxy in front
// of a live endpoint. The endpoint is reached only while the operator has
// approved both the declared-outbound grant and the exact origin; every other
// state is refused before any byte leaves the server.
func TestOutboundEndpointUnreachableWithoutOperatorOptIn(t *testing.T) {
	var hits atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(endpoint.Close)

	const pluginID = "egress-probe"
	const publicOrigin = "https://metadata.example.test"
	policy, err := plugin.NewOutboundPolicy(plugin.OutboundDeclaration{PluginID: pluginID, Origins: []string{publicOrigin}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	operator := &operatorState{policy: policy}
	audit := &countingAudit{}
	causes := causation.NewCausationCap(causation.DefaultLimits(), time.Now)
	host := integrationhost.NewHost(pluginID, integrationhost.Deps{
		Outbound:  integrationhost.NewHardenedOutboundProxy(operator),
		Audit:     audit,
		Causation: causes,
	}, operator, nil)

	request := func(target string) error {
		t.Helper()
		token, err := causes.TokenFor(t.Name(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, err = host.RequestOutbound(causation.WithToken(context.Background(), token), integrationhost.OutboundRequest{URL: target + "/probe"})
		return err
	}
	refused := func(step, target string) {
		t.Helper()
		before := hits.Load()
		if err := request(target); !errors.Is(err, integrationhost.ErrPermissionDenied) {
			t.Fatalf("%s: error = %v, want permission denied", step, err)
		}
		if hits.Load() != before {
			t.Fatalf("%s: endpoint was reached without operator opt-in", step)
		}
	}

	// Declared by the manifest, but the operator has approved nothing.
	refused("grant unapproved", endpoint.URL)
	refused("grant unapproved, declared origin", publicOrigin)

	// Grant approved, origins still unapproved: the declaration alone opens nothing.
	operator.mu.Lock()
	operator.grantApproved = true
	operator.mu.Unlock()
	refused("origin unapproved", endpoint.URL)
	refused("declared origin unapproved", publicOrigin)

	// An operator cannot approve an origin the manifest never declared.
	if _, err := operator.policy.Approve("https://undeclared.example.test"); err == nil {
		t.Fatal("approving an undeclared origin succeeded")
	}

	// Operator opts the exact endpoint origin in: the request now arrives.
	operator.update(t, func(p plugin.OutboundPolicy) (plugin.OutboundPolicy, error) { return p.ApproveLocal(endpoint.URL) })
	if err := request(endpoint.URL); err != nil {
		t.Fatalf("approved endpoint: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("approved endpoint hits = %d, want 1", hits.Load())
	}

	// Revoking the grant closes the path even though the origin stays approved.
	operator.mu.Lock()
	operator.grantApproved = false
	operator.mu.Unlock()
	refused("grant revoked", endpoint.URL)

	// Restoring the grant but revoking the origin closes it again.
	operator.mu.Lock()
	operator.grantApproved = true
	operator.mu.Unlock()
	operator.update(t, func(p plugin.OutboundPolicy) (plugin.OutboundPolicy, error) { return p.RevokeLocal(endpoint.URL) })
	refused("origin revoked", endpoint.URL)

	// A manifest update that changes the declaration drops prior approvals.
	operator.update(t, func(p plugin.OutboundPolicy) (plugin.OutboundPolicy, error) { return p.Approve(publicOrigin) })
	operator.update(t, func(p plugin.OutboundPolicy) (plugin.OutboundPolicy, error) {
		return p.Reconcile(plugin.OutboundDeclaration{PluginID: pluginID, Origins: []string{"https://metadata-v2.example.test"}})
	})
	refused("approval after manifest change", "https://metadata-v2.example.test")

	if got := audit.rows.Load(); got < 1 {
		t.Fatalf("audit rows = %d, want the approved call audited", got)
	}
}
