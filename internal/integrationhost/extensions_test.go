package integrationhost

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/causation"
	"github.com/beamfall/core/internal/store"
)

type testManifestGrantSource struct {
	grants   map[string][]Grant
	declared map[string][]string
}

func (s testManifestGrantSource) Grants(_ context.Context, pluginID string) ([]Grant, error) {
	return append([]Grant(nil), s.grants[pluginID]...), nil
}

func (s testManifestGrantSource) DeclaredPermissions(_ context.Context, pluginID string) ([]string, error) {
	return append([]string(nil), s.declared[pluginID]...), nil
}

type extensionProfileReader map[store.ProfileID][]store.LibraryID

func (r extensionProfileReader) Profile(_ context.Context, id store.ProfileID) (store.Profile, error) {
	libs, ok := r[id]
	if !ok {
		return store.Profile{}, errors.New("profile not found")
	}
	return store.Profile{ID: id, Library: libs}, nil
}

type funcExtensionInvoker func(ctx context.Context, childPluginID, extensionPointID string, payload json.RawMessage, token causation.Token) (json.RawMessage, error)

func (f funcExtensionInvoker) HandleExtension(ctx context.Context, childPluginID, extensionPointID string, payload json.RawMessage, token causation.Token) (json.RawMessage, error) {
	return f(ctx, childPluginID, extensionPointID, payload, token)
}

func connectTestWorkerConn(t *testing.T, sup *Supervisor, caps []string) (net.Conn, negotiationAck) {
	t.Helper()
	token, err := mintToken()
	if err != nil {
		t.Fatal(err)
	}
	sup.mu.Lock()
	sup.token = token
	sup.mu.Unlock()

	srvConn, cliConn := net.Pipe()
	t.Cleanup(func() {
		_ = cliConn.Close()
		_ = srvConn.Close()
	})
	go sup.handleConn(t.Context(), srvConn)

	hsRaw, err := json.Marshal(handshakeFrame{
		Token:        token,
		MinVersion:   1,
		MaxVersion:   1,
		Capabilities: caps,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(cliConn, hsRaw); err != nil {
		t.Fatal(err)
	}
	ackRaw, err := readFrame(cliConn)
	if err != nil {
		t.Fatal(err)
	}
	var ack negotiationAck
	if err := json.Unmarshal(ackRaw, &ack); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		sup.actionMu.Lock()
		ready := sup.actionConn != nil
		sup.actionMu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for supervisor actionConn readiness")
		}
		time.Sleep(time.Millisecond)
	}
	return cliConn, ack
}

func callHostFrame(t *testing.T, conn net.Conn, req hostRequest) hostResponse {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(conn, raw); err != nil {
		t.Fatal(err)
	}
	respRaw, err := readFrame(conn)
	if err != nil {
		t.Fatal(err)
	}
	var resp hostResponse
	if err := json.Unmarshal(respRaw, &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestExtensionsNegotiationOptIn(t *testing.T) {
	supOff := NewSupervisor("plain", Artifact{}, NewHost("plain", Deps{}, nil, nil), nil, nil)
	if len(supOff.capabilities) != 0 {
		t.Fatalf("default capabilities = %v, want empty when Extensions is nil", supOff.capabilities)
	}
	_, ackOff := connectTestWorkerConn(t, supOff, []string{CapabilityExtensionsV1})
	if len(ackOff.Capabilities) != 0 {
		t.Fatalf("negotiated capabilities without Extensions seam = %v, want []", ackOff.Capabilities)
	}

	broker := NewLocalExtensionBroker()
	supOn := NewSupervisor("parent", Artifact{}, NewHost("parent", Deps{Extensions: broker}, nil, nil), nil, nil)
	_, ackOn := connectTestWorkerConn(t, supOn, []string{CapabilityExtensionsV1})
	if len(ackOn.Capabilities) != 1 || ackOn.Capabilities[0] != CapabilityExtensionsV1 {
		t.Fatalf("negotiated capabilities = %v, want [%s]", ackOn.Capabilities, CapabilityExtensionsV1)
	}
}

func TestUDSParentCoreChildExtensionRoundTripWithCausationAndAudit(t *testing.T) {
	now := time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	cap := causation.NewCausationCap(causation.DefaultLimits(), clock)
	token, err := cap.TokenFor("action:parent-run", now)
	if err != nil {
		t.Fatal(err)
	}

	broker := NewLocalExtensionBroker()
	if err := broker.RegisterBinding(ExtensionBinding{
		ParentPluginID:     "parent-worker",
		ExtensionPointID:   "enrich",
		ChildPluginID:      "child-worker",
		Interface:          "beamfall.media.enrich",
		InterfaceVersion:   "1.0.0",
		MaxPayloadBytes:    4096,
		CallTimeoutSeconds: 5,
		MaxConcurrentCalls: 2,
	}); err != nil {
		t.Fatal(err)
	}

	parentAudit := &recordingAudit{}
	parentHost := NewHost("parent-worker", Deps{
		Extensions: broker,
		Audit:      parentAudit,
		Causation:  cap,
	}, testManifestGrantSource{}, clock)
	parentSup := NewSupervisor("parent-worker", Artifact{}, parentHost, nil, clock)
	parentSup.SetGenerationLease((&GenerationFence{}).Acquire())

	childCatalog := &fakeCatalog{}
	childAudit := &recordingAudit{}
	childGrants := testManifestGrantSource{
		declared: map[string][]string{"child-worker": {PermReadCatalog}},
		grants: map[string][]Grant{"child-worker": {{
			PluginID: "child-worker", Kind: PermReadCatalog, Approved: true, AllLibraries: true,
		}}},
	}
	childHost := NewHost("child-worker", Deps{
		Catalog:   childCatalog,
		Audit:     childAudit,
		Causation: cap,
	}, childGrants, clock)
	childSup := NewSupervisor("child-worker", Artifact{}, childHost, nil, clock)
	childSup.SetGenerationLease((&GenerationFence{}).Acquire())
	broker.SetInvoker("child-worker", childSup)

	parentConn, ack := connectTestWorkerConn(t, parentSup, []string{CapabilityExtensionsV1})
	if len(ack.Capabilities) != 1 || ack.Capabilities[0] != CapabilityExtensionsV1 {
		t.Fatalf("parent negotiated capabilities = %v, want %s", ack.Capabilities, CapabilityExtensionsV1)
	}
	childConn, _ := connectTestWorkerConn(t, childSup, nil)

	// Child worker goroutine serves incoming handle-extension, performs a nested Host API
	// read-catalog call, and sends extension-result back on its persistent UDS connection.
	childErrCh := make(chan error, 1)
	go func() {
		raw, err := readFrame(childConn)
		if err != nil {
			childErrCh <- err
			return
		}
		var req hostRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			childErrCh <- err
			return
		}
		if req.Method != methodHandleExtension || req.ExtensionPointID != "enrich" || req.ChildPluginID != "child-worker" {
			childErrCh <- errors.New("unexpected handle-extension request shape")
			return
		}
		if req.Causation != token {
			childErrCh <- errors.New("causation token did not propagate to child worker")
			return
		}
		// Child reads catalog over its own UDS connection before answering handle-extension.
		catReqRaw, err := json.Marshal(hostRequest{Method: methodReadCatalog})
		if err != nil {
			childErrCh <- err
			return
		}
		if err := writeFrame(childConn, catReqRaw); err != nil {
			childErrCh <- err
			return
		}
		catRespRaw, err := readFrame(childConn)
		if err != nil {
			childErrCh <- err
			return
		}
		var catResp hostResponse
		if err := json.Unmarshal(catRespRaw, &catResp); err != nil {
			childErrCh <- err
			return
		}
		if catResp.Err != "" {
			childErrCh <- errors.New("child read-catalog failed: " + catResp.Err)
			return
		}
		replyFrame, _ := json.Marshal(hostRequest{
			Method:    methodExtensionResult,
			RequestID: req.RequestID,
			Payload:   json.RawMessage(`{"tags":["noir"],"input":` + string(req.Payload) + `}`),
		})
		childErrCh <- writeFrame(childConn, replyFrame)
	}()

	// Parent lists extensions first.
	listResp := callHostFrame(t, parentConn, hostRequest{Method: methodExtensionList})
	if listResp.Err != "" {
		t.Fatalf("extension-list error: %s", listResp.Err)
	}
	var bindings []ExtensionBinding
	if err := json.Unmarshal(listResp.Data, &bindings); err != nil || len(bindings) != 1 || bindings[0].ChildPluginID != "child-worker" {
		t.Fatalf("extension-list data = %s (err=%v)", listResp.Data, err)
	}

	// Parent invokes child through Core over UDS.
	invokeResp := callHostFrame(t, parentConn, hostRequest{
		Method:           methodExtensionInvoke,
		ExtensionPointID: "enrich",
		ChildPluginID:    "child-worker",
		Payload:          json.RawMessage(`{"media":"m1"}`),
		Causation:        token,
	})
	if invokeResp.Err != "" {
		t.Fatalf("extension-invoke error: %s", invokeResp.Err)
	}
	if err := <-childErrCh; err != nil {
		t.Fatalf("child worker goroutine: %v", err)
	}
	var got ExtensionInvokeResponse
	if err := json.Unmarshal(invokeResp.Data, &got); err != nil {
		t.Fatal(err)
	}
	if got.ChildPluginID != "child-worker" || !strings.Contains(string(got.Payload), `"noir"`) {
		t.Fatalf("unexpected extension response: %+v (%s)", got, got.Payload)
	}
	if len(parentAudit.actions) != 1 || parentAudit.actions[0] != store.ActivityPluginExtensionInvoke {
		t.Fatalf("parent audit = %v, want [%s]", parentAudit.actions, store.ActivityPluginExtensionInvoke)
	}
	if len(childAudit.actions) != 1 || childAudit.actions[0] != store.ActivityPluginCatalogRead {
		t.Fatalf("child audit = %v, want [%s]", childAudit.actions, store.ActivityPluginCatalogRead)
	}
}

func TestBrokerPolicyDepthCyclePayloadTimeoutConcurrencyAndFailClosed(t *testing.T) {
	ctx := t.Context()
	cap := causation.NewCausationCap(causation.DefaultLimits(), time.Now)
	token, err := cap.TokenFor("root", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ctxWithToken := causation.WithToken(ctx, token)

	// Host without Extensions fails closed.
	dormantHost := NewHost("parent", Deps{Audit: &recordingAudit{}, Causation: cap}, nil, nil)
	if _, err := dormantHost.ListExtensions(ctx); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("ListExtensions without broker = %v, want ErrPermissionDenied", err)
	}
	if _, err := dormantHost.InvokeExtension(ctxWithToken, "slot", "child", json.RawMessage(`{}`)); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("InvokeExtension without broker = %v, want ErrPermissionDenied", err)
	}

	broker := NewLocalExtensionBroker()
	if err := broker.RegisterBinding(ExtensionBinding{
		ParentPluginID:     "parent",
		ExtensionPointID:   "slot",
		ChildPluginID:      "child",
		Interface:          "beamfall.slot",
		InterfaceVersion:   "1.0.0",
		MaxPayloadBytes:    16,
		CallTimeoutSeconds: 1,
		MaxConcurrentCalls: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// Cycle / depth-1 registration rejected.
	if err := broker.RegisterBinding(ExtensionBinding{
		ParentPluginID: "child", ExtensionPointID: "nested", ChildPluginID: "grandchild",
	}); !errors.Is(err, ErrExtensionPolicy) {
		t.Fatalf("child acting as parent = %v, want ErrExtensionPolicy", err)
	}

	audit := &recordingAudit{}
	host := NewHost("parent", Deps{Extensions: broker, Audit: audit, Causation: cap}, nil, nil)

	// Self-call refused.
	if _, err := host.InvokeExtension(ctxWithToken, "slot", "parent", json.RawMessage(`{}`)); !errors.Is(err, ErrExtensionPolicy) {
		t.Fatalf("self invocation = %v, want ErrExtensionPolicy", err)
	}
	// Oversize payload refused against slot ceiling before audit.
	if _, err := broker.InvokeExtension(ctxWithToken, ExtensionInvokeRequest{
		ParentPluginID: "parent", ExtensionPointID: "slot", ChildPluginID: "child", Payload: json.RawMessage(`"12345678901234567"`),
	}); !errors.Is(err, ErrExtensionPolicy) {
		t.Fatalf("oversize request payload = %v, want ErrExtensionPolicy", err)
	}
	// Missing CausationToken refused.
	if _, err := host.InvokeExtension(ctx, "slot", "child", json.RawMessage(`{}`)); err == nil {
		t.Fatal("missing causation token allowed")
	}

	// Depth-1 nested call from inside an active child invocation fails closed.
	broker.SetInvoker("child", funcExtensionInvoker(func(callCtx context.Context, _, _ string, _ json.RawMessage, _ causation.Token) (json.RawMessage, error) {
		_, nestedErr := broker.InvokeExtension(callCtx, ExtensionInvokeRequest{
			ParentPluginID: "other", ExtensionPointID: "x", ChildPluginID: "child", Payload: json.RawMessage(`{}`),
		})
		if !errors.Is(nestedErr, ErrExtensionPolicy) {
			return nil, errors.New("expected depth-1 policy failure")
		}
		return json.RawMessage(`{"ok":true}`), nil
	}))
	if _, err := host.InvokeExtension(ctxWithToken, "slot", "child", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("depth-1 check failed: %v", err)
	}

	// Oversize response refused.
	broker.SetInvoker("child", funcExtensionInvoker(func(context.Context, string, string, json.RawMessage, causation.Token) (json.RawMessage, error) {
		return json.RawMessage(`"way-too-long-response-payload"`), nil
	}))
	if _, err := host.InvokeExtension(ctxWithToken, "slot", "child", json.RawMessage(`{}`)); !errors.Is(err, ErrExtensionPolicy) {
		t.Fatalf("oversize reply = %v, want ErrExtensionPolicy", err)
	}

	// Concurrency cap (MaxConcurrentCalls=1): second concurrent call fails when ctx cancels.
	started := make(chan struct{})
	release := make(chan struct{})
	broker.SetInvoker("child", funcExtensionInvoker(func(callCtx context.Context, _, _ string, _ json.RawMessage, _ causation.Token) (json.RawMessage, error) {
		close(started)
		select {
		case <-release:
			return json.RawMessage(`{}`), nil
		case <-callCtx.Done():
			return nil, callCtx.Err()
		}
	}))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = host.InvokeExtension(ctxWithToken, "slot", "child", json.RawMessage(`{}`))
	}()
	<-started
	waitCtx, cancelWait := context.WithTimeout(ctxWithToken, 50*time.Millisecond)
	defer cancelWait()
	if _, err := broker.InvokeExtension(waitCtx, ExtensionInvokeRequest{
		ParentPluginID: "parent", ExtensionPointID: "slot", ChildPluginID: "child", Payload: json.RawMessage(`{}`),
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("concurrency cap wait err = %v, want context.DeadlineExceeded", err)
	}
	close(release)
	wg.Wait()
}

func TestAttenuatedGrantSourcePermissionsAndRevealIntersection(t *testing.T) {
	ctx := t.Context()
	profiles := extensionProfileReader{
		"prof-parent": {"lib-1", "lib-2"},
		"prof-child":  {"lib-2", "lib-3"},
	}
	baseGrants := testManifestGrantSource{
		declared: map[string][]string{
			"parent": {PermReadCatalog, PermStatusWrite, PermWriteMetadata, PermWriteWatchState},
			"child":  {PermReadCatalog, PermStatusWrite, PermPluginSecret, PermWriteMetadata, PermWriteWatchState},
		},
		grants: map[string][]Grant{
			"parent": {
				{PluginID: "parent", Kind: PermReadCatalog, Approved: true, BoundProfileID: "prof-parent"},
				{PluginID: "parent", Kind: PermStatusWrite, Approved: false}, // unapproved on parent
				{PluginID: "parent", Kind: PermWriteMetadata, Approved: true, AllLibraries: true},
				{PluginID: "parent", Kind: PermWriteWatchState, Approved: true, BoundProfileID: "prof-parent"},
			},
			"child": {
				{PluginID: "child", Kind: PermReadCatalog, Approved: true, BoundProfileID: "prof-child"},
				{PluginID: "child", Kind: PermStatusWrite, Approved: true},
				{PluginID: "child", Kind: PermPluginSecret, Approved: true},   // not in parent or ceiling
				{PluginID: "child", Kind: PermWriteMetadata, Approved: false}, // unapproved on child
				{PluginID: "child", Kind: PermWriteWatchState, Approved: true, BoundProfileID: "prof-child"},
			},
		},
	}

	attenuated := AttenuatedGrantSource{
		Parent:         baseGrants,
		Child:          baseGrants,
		Profiles:       profiles,
		ParentPluginID: "parent",
		ChildPluginID:  "child",
		Binding: ExtensionBinding{
			ParentPluginID:       "parent",
			ExtensionPointID:     "slot",
			ChildPluginID:        "child",
			PermissionCeiling:    []string{PermReadCatalog, PermStatusWrite, PermWriteWatchState},
			RequestedPermissions: []string{PermReadCatalog, PermStatusWrite, PermPluginSecret, PermWriteWatchState},
		},
	}

	declared, err := attenuated.DeclaredPermissions(ctx, "child")
	if err != nil {
		t.Fatal(err)
	}
	// Only read-catalog, status-write, and write-watch-state survive all 4 sets.
	wantDeclared := []string{PermReadCatalog, PermStatusWrite, PermWriteWatchState}
	if len(declared) != len(wantDeclared) {
		t.Fatalf("DeclaredPermissions = %v, want %v", declared, wantDeclared)
	}
	for i, want := range wantDeclared {
		if declared[i] != want {
			t.Fatalf("DeclaredPermissions[%d] = %q, want %q", i, declared[i], want)
		}
	}

	grants, err := attenuated.Grants(ctx, "child")
	if err != nil {
		t.Fatal(err)
	}
	// status-write lacks parent approval; write-watch-state has mismatched profiles -> only read-catalog survives!
	if len(grants) != 1 || grants[0].Kind != PermReadCatalog {
		t.Fatalf("attenuated grants = %+v, want only read-catalog", grants)
	}

	cat := &fakeCatalog{}
	h := NewHost("child", Deps{Catalog: cat, Profiles: profiles, Audit: &recordingAudit{}}, attenuated, nil)
	if _, err := h.ReadCatalog(ctx); err != nil {
		t.Fatalf("ReadCatalog: %v", err)
	}
	if cat.gotFilter.AllLibraries || cat.gotFilter.Revealed {
		t.Fatalf("attenuated catalog filter = %+v, want !AllLibraries && !Revealed", cat.gotFilter)
	}
	if len(cat.gotFilter.AllowedIDs) != 1 || cat.gotFilter.AllowedIDs[0] != "lib-2" {
		t.Fatalf("attenuated catalog AllowedIDs = %v, want [lib-2]", cat.gotFilter.AllowedIDs)
	}
	if _, err := h.GetSecret(ctx, "k"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("GetSecret outside attenuated set = %v, want ErrPermissionDenied", err)
	}
	if err := h.WriteStatus(ctx, "ok", "detail"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("WriteStatus unapproved on parent = %v, want ErrPermissionDenied", err)
	}
}
