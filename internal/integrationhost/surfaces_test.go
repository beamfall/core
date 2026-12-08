package integrationhost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/pluginsurface"
	"github.com/beamfall/core/internal/store"
)

type memoryPluginStateStore struct {
	data map[string]map[string]pluginsurface.StateEntry
}

func (m *memoryPluginStateStore) GetPluginWorkerState(_ context.Context, pluginID, key string) (pluginsurface.StateEntry, bool, error) {
	if m.data == nil {
		return pluginsurface.StateEntry{}, false, nil
	}
	entry, ok := m.data[pluginID][key]
	return entry, ok, nil
}

func (m *memoryPluginStateStore) PutPluginWorkerState(_ context.Context, pluginID, key string, value json.RawMessage, now time.Time) error {
	if m.data == nil {
		m.data = map[string]map[string]pluginsurface.StateEntry{}
	}
	if m.data[pluginID] == nil {
		m.data[pluginID] = map[string]pluginsurface.StateEntry{}
	}
	m.data[pluginID][key] = pluginsurface.StateEntry{Key: key, Value: value, UpdatedAt: now}
	return nil
}

func (m *memoryPluginStateStore) DeletePluginWorkerState(_ context.Context, pluginID, key string) error {
	if m.data != nil && m.data[pluginID] != nil {
		delete(m.data[pluginID], key)
	}
	return nil
}

func (m *memoryPluginStateStore) ListPluginWorkerState(_ context.Context, pluginID, prefix string, limit int) ([]pluginsurface.StateEntry, error) {
	if m.data == nil {
		return []pluginsurface.StateEntry{}, nil
	}
	var out []pluginsurface.StateEntry
	for k, v := range m.data[pluginID] {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			out = append(out, v)
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

type fakeExternalIDLookup struct {
	gotFilter store.LibraryFilter
	matches   map[string]string
}

func (f *fakeExternalIDLookup) LookupExternalIDs(_ context.Context, filter store.LibraryFilter, ids []pluginsurface.ExternalIDQuery) (map[string]string, error) {
	f.gotFilter = filter
	out := make(map[string]string)
	for _, id := range ids {
		k := strings.ToLower(id.Scheme) + ":" + id.Value
		if m, ok := f.matches[k]; ok {
			out[k] = m
		}
	}
	return out, nil
}

type stubProfilesReader struct {
	profiles map[store.ProfileID]store.Profile
}

func (s stubProfilesReader) Profile(_ context.Context, id store.ProfileID) (store.Profile, error) {
	p, ok := s.profiles[id]
	if !ok {
		return store.Profile{}, errors.New("profile not found")
	}
	return p, nil
}

func TestHostPluginStateAndRevealFilteredExternalIDLookup(t *testing.T) {
	clock := func() time.Time { return time.Unix(1700, 0).UTC() }
	stateStore := &memoryPluginStateStore{}
	lookup := &fakeExternalIDLookup{
		matches: map[string]string{"tmdb:603": "media-matrix"},
	}
	grants := fixedGrants{
		grants: map[string][]Grant{
			"requests": {
				{PluginID: "requests", Kind: PermStatusWrite, Approved: true},
				{PluginID: "requests", Kind: PermReadCatalog, Approved: true, AllLibraries: true},
			},
		},
	}
	profiles := stubProfilesReader{
		profiles: map[store.ProfileID]store.Profile{
			"alice": {ID: "alice", Library: []store.LibraryID{"lib-main"}},
		},
	}
	audit := &recordingAudit{}
	h := NewHost("requests", Deps{
		State:            stateStore,
		ExternalIDLookup: lookup,
		Profiles:         profiles,
		Audit:            audit,
	}, grants, clock)

	if err := h.PutPluginState(context.Background(), "policy", json.RawMessage(`{"requireApproval":true}`)); err != nil {
		t.Fatalf("PutPluginState failed: %v", err)
	}
	entry, err := h.GetPluginState(context.Background(), "policy")
	if err != nil || entry == nil || !strings.Contains(string(entry.Value), "requireApproval") {
		t.Fatalf("GetPluginState = %+v err=%v", entry, err)
	}
	list, err := h.ListPluginState(context.Background(), "pol", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListPluginState = %+v err=%v", list, err)
	}

	// Reveal filtering: grant had AllLibraries=true, but intersection with Profile's
	// library list must drop AllLibraries and keep Revealed=false.
	matches, err := h.LookupExternalIDs(context.Background(), "alice", []pluginsurface.ExternalIDQuery{{Scheme: "tmdb", Value: "603"}})
	if err != nil {
		t.Fatalf("LookupExternalIDs failed: %v", err)
	}
	if matches["tmdb:603"] != "media-matrix" {
		t.Fatalf("matches = %+v", matches)
	}
	if lookup.gotFilter.Revealed || lookup.gotFilter.AllLibraries || len(lookup.gotFilter.AllowedIDs) != 1 || lookup.gotFilter.AllowedIDs[0] != "lib-main" {
		t.Fatalf("Reveal-filtered effective LibraryFilter unexpected: %+v", lookup.gotFilter)
	}

	if err := h.DeletePluginState(context.Background(), "policy"); err != nil {
		t.Fatalf("DeletePluginState failed: %v", err)
	}
	missing, err := h.GetPluginState(context.Background(), "policy")
	if err != nil || missing != nil {
		t.Fatalf("deleted entry still returned: %+v err=%v", missing, err)
	}
}

func TestSupervisorPluginSurfaceQueryAndActionOverUDS(t *testing.T) {
	clock := func() time.Time { return time.Unix(1800, 0).UTC() }
	stateStore := &memoryPluginStateStore{}
	grants := fixedGrants{
		grants: map[string][]Grant{
			"requests": {{PluginID: "requests", Kind: PermStatusWrite, Approved: true}},
		},
	}
	h := NewHost("requests", Deps{State: stateStore}, grants, clock)
	sup := NewSupervisor("requests", Artifact{}, h, nil, clock)
	sup.SetGenerationLease((&GenerationFence{}).Acquire())

	conn, ack := connectTestWorkerConn(t, sup, []string{CapabilityPluginSurfaceV1})
	if len(ack.Capabilities) != 1 || ack.Capabilities[0] != CapabilityPluginSurfaceV1 {
		t.Fatalf("negotiated caps = %v, want [%s]", ack.Capabilities, CapabilityPluginSurfaceV1)
	}
	if !sup.Connected() {
		t.Fatal("supervisor should report Connected() after handshake")
	}

	workerErr := make(chan error, 1)
	go func() {
		for range 2 {
			raw, err := readFrame(conn)
			if err != nil {
				workerErr <- err
				return
			}
			var req hostRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				workerErr <- err
				return
			}
			switch req.Method {
			case methodSurfaceQuery:
				if req.SurfaceQuery == nil || req.SurfaceQuery.Caller.ProfileID != "alice" {
					workerErr <- errors.New("unexpected surface-query caller")
					return
				}
				// Worker calls state-put back over UDS before answering surface-result.
				putRaw, _ := json.Marshal(hostRequest{
					Method:  methodStatePut,
					Ref:     "last-query",
					Payload: json.RawMessage(`{"q":"dune"}`),
				})
				if err := writeFrame(conn, putRaw); err != nil {
					workerErr <- err
					return
				}
				putRespRaw, err := readFrame(conn)
				if err != nil {
					workerErr <- err
					return
				}
				var putResp hostResponse
				if err := json.Unmarshal(putRespRaw, &putResp); err != nil || putResp.Err != "" {
					workerErr <- errors.New("state-put over UDS failed")
					return
				}
				payload, _ := json.Marshal(pluginsurface.QueryResponse{
					Title: "<script>bad</script>External Search",
					Items: []pluginsurface.SurfaceItem{{
						ID:         "tmdb:1",
						Title:      "<b>Dune</b>",
						BadgeLabel: "Available",
						BadgeTone:  "success",
					}},
				})
				reply, _ := json.Marshal(hostRequest{
					Method:    methodSurfaceResult,
					RequestID: req.RequestID,
					Payload:   payload,
				})
				if err := writeFrame(conn, reply); err != nil {
					workerErr <- err
					return
				}
			case methodSurfaceAction:
				payload, _ := json.Marshal(pluginsurface.ActionResponse{
					OK:      true,
					Message: "Submitted cleanly",
					Refresh: true,
				})
				reply, _ := json.Marshal(hostRequest{
					Method:    methodSurfaceResult,
					RequestID: req.RequestID,
					Payload:   payload,
				})
				if err := writeFrame(conn, reply); err != nil {
					workerErr <- err
					return
				}
			}
		}
		workerErr <- nil
	}()

	qResp, err := sup.QueryPluginSurface(context.Background(), "requests", pluginsurface.QueryRequest{
		SurfaceID: "search",
		Query:     "dune",
		Caller:    pluginsurface.CallerContext{ProfileID: "alice"},
	})
	if err != nil {
		t.Fatalf("QueryPluginSurface failed: %v", err)
	}
	if qResp.Title != "badExternal Search" || len(qResp.Items) != 1 || qResp.Items[0].Title != "Dune" {
		t.Fatalf("sanitized query response = %+v", qResp)
	}

	aResp, err := sup.InvokePluginSurfaceAction(context.Background(), "requests", pluginsurface.ActionRequest{
		SurfaceID: "search",
		ActionID:  "submit",
		Payload:   json.RawMessage(`{"id":"tmdb:1"}`),
		Caller:    pluginsurface.CallerContext{ProfileID: "alice"},
	})
	if err != nil || !aResp.OK || !aResp.Refresh || aResp.Message != "Submitted cleanly" {
		t.Fatalf("InvokePluginSurfaceAction = %+v err=%v", aResp, err)
	}
	if err := <-workerErr; err != nil {
		t.Fatalf("worker goroutine err = %v", err)
	}
}
