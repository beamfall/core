package subtitlesearch

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
)

func TestProviderRegistryReplacePrefixAtomicAndDynamicService(t *testing.T) {
	reg := NewProviderRegistry()
	var builtinBuilds atomic.Int32
	if err := reg.Register(ProviderRegistration{
		ID:      "builtin-sub",
		Origins: []string{"https://builtin.example"},
		New: func(Egress, func(string) (string, error), string) Provider {
			builtinBuilds.Add(1)
			return registryStubProvider{id: "builtin-sub", body: []byte("1\n00:00:01,000 --> 00:00:02,000\nBuiltin\n")}
		},
	}); err != nil {
		t.Fatal(err)
	}

	svc := NewServiceWithRegistry(reg, nil, nil, "Beamfall test")
	if !svc.Enabled() {
		t.Fatal("expected service enabled with builtin provider")
	}
	if builtinBuilds.Load() != 1 {
		t.Fatalf("expected 1 builtin build, got %d", builtinBuilds.Load())
	}

	// Add initial WASM providers.
	if err := svc.SetDynamicProviders("wasm-", []ProviderRegistration{
		{
			ID:      "wasm-alpha",
			Origins: []string{"https://alpha.example"},
			New: func(Egress, func(string) (string, error), string) Provider {
				return registryStubProvider{id: "wasm-alpha", body: []byte("WEBVTT\n\n00:01.000 --> 00:02.000\nAlpha\n")}
			},
		},
	}); err != nil {
		t.Fatalf("SetDynamicProviders initial: %v", err)
	}
	if ids := reg.IDs(); !slices.Equal(ids, []string{"builtin-sub", "wasm-alpha"}) {
		t.Fatalf("IDs = %v, want [builtin-sub wasm-alpha]", ids)
	}
	if got, err := svc.Download(context.Background(), "wasm-alpha", "1"); err != nil || string(got) == "" {
		t.Fatalf("Download wasm-alpha = (%q, %v)", got, err)
	}
	if builtinBuilds.Load() != 1 {
		t.Fatalf("builtin provider should not be rebuilt on wasm reload, got %d", builtinBuilds.Load())
	}

	// Rejected reload (wrong prefix) leaves existing registry state untouched.
	if err := reg.ReplacePrefix("wasm-", []ProviderRegistration{
		{
			ID:      "other-bad",
			Origins: []string{"https://bad.example"},
			New: func(Egress, func(string) (string, error), string) Provider {
				return registryStubProvider{id: "other-bad"}
			},
		},
	}); err == nil {
		t.Fatal("expected ReplacePrefix to reject mismatched prefix")
	}
	if ids := reg.IDs(); !slices.Equal(ids, []string{"builtin-sub", "wasm-alpha"}) {
		t.Fatalf("IDs mutated on rejected reload: %v", ids)
	}

	// Valid reload swaps wasm-alpha -> wasm-beta immediately without restarting Service.
	if err := reg.ReplacePrefix("wasm-", []ProviderRegistration{
		{
			ID:      "wasm-beta",
			Origins: []string{"https://beta.example"},
			New: func(Egress, func(string) (string, error), string) Provider {
				return registryStubProvider{id: "wasm-beta", body: []byte("WEBVTT\n\n00:01.000 --> 00:02.000\nBeta\n")}
			},
		},
	}); err != nil {
		t.Fatalf("ReplacePrefix beta: %v", err)
	}
	if _, err := svc.Download(context.Background(), "wasm-alpha", "1"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("removed wasm-alpha should be disabled, got %v", err)
	}
	if got, err := svc.Download(context.Background(), "wasm-beta", "1"); err != nil || string(got) == "" {
		t.Fatalf("Download wasm-beta = (%q, %v)", got, err)
	}
	if builtinBuilds.Load() != 1 {
		t.Fatalf("builtin provider should remain cached, got %d builds", builtinBuilds.Load())
	}

	// Empty reload clears all wasm-* providers cleanly.
	if err := reg.ReplacePrefix("wasm-", nil); err != nil {
		t.Fatalf("ReplacePrefix clear: %v", err)
	}
	if ids := reg.IDs(); !slices.Equal(ids, []string{"builtin-sub"}) {
		t.Fatalf("IDs after clear = %v, want [builtin-sub]", ids)
	}
	statuses := svc.Status(context.Background())
	if len(statuses) != 1 || statuses[0].ID != "builtin-sub" {
		t.Fatalf("Status after clear = %+v", statuses)
	}
}

func TestServiceSetDynamicProvidersWithoutRegistry(t *testing.T) {
	svc := NewService()
	if svc.Enabled() {
		t.Fatal("empty service should be disabled")
	}
	if err := svc.SetDynamicProviders("wasm-", []ProviderRegistration{
		{
			ID:      "wasm-one",
			Origins: []string{"https://one.example"},
			New: func(Egress, func(string) (string, error), string) Provider {
				return registryStubProvider{id: "wasm-one", body: []byte("WEBVTT\n\n00:01.000 --> 00:02.000\nOne\n")}
			},
		},
	}); err != nil {
		t.Fatalf("SetDynamicProviders: %v", err)
	}
	if !svc.Enabled() {
		t.Fatal("expected service enabled after SetDynamicProviders")
	}
	results, err := svc.Search(context.Background(), Query{Title: "Sample"})
	if err != nil || len(results) != 1 || results[0].Provider != "wasm-one" {
		t.Fatalf("Search = (%+v, %v)", results, err)
	}
	if err := svc.SetDynamicProviders("wasm-", nil); err != nil {
		t.Fatalf("clear SetDynamicProviders: %v", err)
	}
	if svc.Enabled() {
		t.Fatal("expected service disabled after clearing dynamic providers")
	}
}

func TestServiceRegistryVersionGuardIsMonotonic(t *testing.T) {
	reg := NewProviderRegistry()
	svc := NewServiceWithRegistry(reg, nil, nil, "Beamfall test")

	started := make(chan struct{})
	release := make(chan struct{})
	if err := reg.ReplacePrefix("wasm-", []ProviderRegistration{{
		ID:      "wasm-v1",
		Origins: []string{"https://v1.example"},
		New: func(Egress, func(string) (string, error), string) Provider {
			close(started)
			<-release
			return registryStubProvider{id: "wasm-v1"}
		},
	}}); err != nil {
		t.Fatal(err)
	}

	done := make(chan []ProviderStatus, 1)
	go func() {
		done <- svc.Status(context.Background())
	}()

	<-started
	if err := reg.ReplacePrefix("wasm-", []ProviderRegistration{{
		ID:      "wasm-v2",
		Origins: []string{"https://v2.example"},
		New: func(Egress, func(string) (string, error), string) Provider {
			return registryStubProvider{id: "wasm-v2"}
		},
	}}); err != nil {
		t.Fatal(err)
	}

	mid := svc.Status(context.Background())
	if len(mid) != 1 || mid[0].ID != "wasm-v2" {
		t.Fatalf("newer Status = %+v, want [wasm-v2]", mid)
	}

	close(release)
	<-done

	// Assert internal state directly before calling Status again, since Status
	// would otherwise repair a stale overwrite on a subsequent registry check.
	reg.mu.RLock()
	wantVersion := reg.version
	reg.mu.RUnlock()
	svc.mu.Lock()
	gotVersion := svc.regVersion
	hasV2 := svc.regProviders["wasm-v2"].provider != nil
	gotLen := len(svc.regProviders)
	svc.mu.Unlock()
	if gotVersion != wantVersion {
		t.Fatalf("svc.regVersion = %d, want %d (stale rebuild overwrote newer version)", gotVersion, wantVersion)
	}
	if gotLen != 1 || !hasV2 {
		t.Fatalf("svc.regProviders len=%d hasV2=%v, want 1 and true", gotLen, hasV2)
	}

	final := svc.Status(context.Background())
	if len(final) != 1 || final[0].ID != "wasm-v2" {
		t.Fatalf("stale v1 rebuild overwrote newer v2 state: %+v", final)
	}
}
