package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestIntegrationManagerFencesCrashRestartDisableAndBoundsStop(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	const pluginID = "fixture"
	if err := st.SetIntegrationWorker(ctx, store.IntegrationWorkerRow{PluginID: pluginID, State: "running"}, time.Now()); err != nil {
		t.Fatal(err)
	}

	var launches atomic.Int32
	var active atomic.Int32
	var maximum atomic.Int32
	restarted := make(chan struct{})
	m := &integrationManager{
		st: st, pluginID: pluginID, logger: slog.Default(),
		waitRestart: func(context.Context, time.Duration) error { return nil },
		runSupervisor: func(runCtx context.Context) error {
			launch := launches.Add(1)
			current := active.Add(1)
			defer active.Add(-1)
			for observed := maximum.Load(); current > observed && !maximum.CompareAndSwap(observed, current); observed = maximum.Load() {
			}
			if launch == 1 {
				return integrationhost.ErrWorkerExited
			}
			if launch == 2 {
				close(restarted)
			}
			<-runCtx.Done()
			return context.Cause(runCtx)
		},
	}
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	select {
	case <-restarted:
	case <-time.After(time.Second):
		t.Fatal("worker did not restart after crash")
	}
	if err := m.Run(ctx); !errors.Is(err, errIntegrationManagerRunning) {
		t.Fatalf("overlapping manager Run = %v, want already-running fence", err)
	}
	worker, _, err := st.IntegrationWorker(ctx, pluginID)
	if err != nil {
		t.Fatal(err)
	}
	worker.State = "disabled"
	if err := st.SetIntegrationWorker(ctx, worker, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, integrationhost.ErrPluginDeactivated) {
			t.Fatalf("disable result = %v, want plugin deactivated", err)
		}
	case <-time.After(time.Second):
		t.Fatal("disable did not retire the current generation")
	}
	if got := launches.Load(); got != 2 {
		t.Fatalf("launches = %d, want crash + one replacement", got)
	}
	if got := maximum.Load(); got != 1 {
		t.Fatalf("overlapping worker generations = %d", got)
	}
	worker, _, err = st.IntegrationWorker(ctx, pluginID)
	if err != nil {
		t.Fatal(err)
	}
	if worker.State != "disabled" {
		t.Fatalf("disable retirement rewrote state to %q", worker.State)
	}

	bounded := &integrationManager{stopBound: 10 * time.Millisecond}
	if err := bounded.waitForRetirement(make(chan error)); !errors.Is(err, errIntegrationWorkerStop) {
		t.Fatalf("bounded stop = %v, want timeout", err)
	}
}

func TestIntegrationManagerDoesNotRestartWhileAdmittedPublicationIsRunning(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	const pluginID = "fixture"
	if err := st.SetIntegrationWorker(ctx, store.IntegrationWorkerRow{PluginID: pluginID, State: "running"}, time.Now()); err != nil {
		t.Fatal(err)
	}

	publicationStarted := make(chan struct{})
	releasePublication := make(chan struct{})
	release := sync.OnceFunc(func() { close(releasePublication) })
	defer release()
	publicationDone := make(chan struct{})
	var launches atomic.Int32
	m := &integrationManager{
		st: st, pluginID: pluginID, logger: slog.Default(), stopBound: 20 * time.Millisecond,
		waitRestart: func(context.Context, time.Duration) error { return nil },
	}
	m.runSupervisor = func(context.Context) error {
		if launches.Add(1) != 1 {
			return errors.New("replacement started before prior publication retired")
		}
		lease := m.lease
		go func() {
			defer close(publicationDone)
			_ = lease.Guard(func() {
				close(publicationStarted)
				<-releasePublication
			})
		}()
		<-publicationStarted
		return integrationhost.ErrWorkerExited
	}

	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	var err error
	select {
	case err = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("bounded retirement did not return")
	}
	release()
	select {
	case <-publicationDone:
	case <-time.After(3 * time.Second):
		t.Fatal("publication did not finish after release")
	}
	if !errors.Is(err, errIntegrationWorkerStop) {
		t.Fatalf("crash with admitted publication = %v, want bounded retirement error", err)
	}
	if got := launches.Load(); got != 1 {
		t.Fatalf("worker launches = %d, want no replacement while publication is running", got)
	}
}

func TestIntegrationWorkerRelaunchesAfterReEnableAndAppliedUpdate(t *testing.T) {
	st := storetest.Open(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const pluginID = "fixture"
	writeObject := func(content string) string {
		t.Helper()
		sum := sha256.Sum256([]byte(content))
		digest := hex.EncodeToString(sum[:])
		dir := filepath.Join(st.IntegrationArtifactRoot(), "sha256")
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, digest), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return digest
	}
	original := writeObject("worker v1")
	setRow := func(state, digest string) {
		t.Helper()
		if err := st.SetIntegrationWorker(ctx, store.IntegrationWorkerRow{
			PluginID: pluginID, State: state, ArtifactSHA256: digest,
		}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	setRow("running", original)

	launched := make(chan string, 8)
	worker := &integrationManager{
		st: st, pluginID: pluginID, logger: slog.Default(), lifecycle: integrationLifecycle(st),
		artifact: integrationhost.Artifact{
			PluginID: pluginID, VerifiedSHA256: original,
			Path: filepath.Join(st.IntegrationArtifactRoot(), "sha256", original),
		},
		waitRestart: func(context.Context, time.Duration) error { return nil },
	}
	worker.runSupervisor = func(runCtx context.Context) error {
		worker.mu.Lock()
		digest := worker.artifact.VerifiedSHA256
		worker.mu.Unlock()
		launched <- digest
		<-runCtx.Done()
		return context.Cause(runCtx)
	}
	manager := &integrationManager{st: st, logger: slog.Default(), workers: map[string]*integrationManager{pluginID: worker}}
	done := make(chan error, 1)
	go func() { done <- manager.Run(ctx) }()

	expectLaunch := func(step, digest string) {
		t.Helper()
		select {
		case got := <-launched:
			if got != digest {
				t.Fatalf("%s launched artifact %s, want %s", step, got, digest)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: worker was not running again without a restart", step)
		}
	}
	expectLaunch("boot", original)

	setRow("disabled", original)
	time.Sleep(10 * pluginActivationPollInterval)
	select {
	case got := <-launched:
		t.Fatalf("disabled worker launched %s", got)
	default:
	}
	setRow("installed", original)
	expectLaunch("disable→enable", original)

	updated := writeObject("worker v2")
	setRow("installed", updated) // the row ApplyUpdate leaves for an approved candidate
	expectLaunch("ApplyUpdate", updated)

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("manager did not stop after cancel")
	}
}

func TestIntegrationWorkerDisabledAtBootLaunchesOnceEnabled(t *testing.T) {
	st := storetest.Open(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const pluginID = "fixture"
	installIntegrationWorkerFixture(t, ctx, st, pluginID, false)
	row, _, err := st.IntegrationWorker(ctx, pluginID)
	if err != nil {
		t.Fatal(err)
	}
	row.State = "disabled"
	if err := st.SetIntegrationWorker(ctx, row, time.Now()); err != nil {
		t.Fatal(err)
	}
	lifecycle := integrationLifecycle(st)
	manager, err := buildIntegrationManager(ctx, st, nil, secretFiles{dir: t.TempDir()}, lifecycle, slog.Default(), "")
	if err != nil {
		t.Fatal(err)
	}
	if manager == nil || manager.workers[pluginID] == nil {
		t.Fatalf("manager = %+v, want the disabled worker supervised", manager)
	}
	worker := manager.workers[pluginID]
	if _, registered, err := lifecycle.OutboundPolicy(ctx, pluginID); err != nil || registered {
		t.Fatalf("disabled worker outbound declaration registered=%v err=%v, want none at boot", registered, err)
	}
	launched := make(chan string, 4)
	worker.runSupervisor = func(runCtx context.Context) error {
		worker.mu.Lock()
		digest := worker.artifact.VerifiedSHA256
		worker.mu.Unlock()
		launched <- digest
		<-runCtx.Done()
		return context.Cause(runCtx)
	}
	done := make(chan error, 1)
	go func() { done <- manager.Run(ctx) }()

	select {
	case <-launched:
		t.Fatal("disabled worker launched before it was enabled")
	case <-time.After(4 * pluginActivationPollInterval):
	}
	row.State = "installed"
	if err := st.SetIntegrationWorker(ctx, row, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case digest := <-launched:
		if digest != row.ArtifactSHA256 {
			t.Fatalf("enabled worker launched artifact %q, want verified %q", digest, row.ArtifactSHA256)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker disabled at boot did not launch after enable without a restart")
	}
	if _, registered, err := lifecycle.OutboundPolicy(ctx, pluginID); err != nil || !registered {
		t.Fatalf("enabled worker outbound declaration registered=%v err=%v, want registered before launch", registered, err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("manager did not stop")
	}
}

func TestIntegrationWorkerRewiresExtensionsForReloadedManifest(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	fixture, err := os.ReadFile(filepath.Join("..", "plugin", "testdata", "package-integration.json")) // #nosec G304 -- fixed test fixture path.
	if err != nil {
		t.Fatal(err)
	}
	parentManifest, err := plugin.ParsePackageManifest(fixture)
	if err != nil {
		t.Fatal(err)
	}
	parentManifest.ID = "parent-ext"
	parentManifest.ExtensionPoints = []plugin.ExtensionPointSpec{{
		ID: "slot", Interface: "beamfall.media.slot", APIFloor: "1.0.0", APICeiling: "2.0.0",
		DisplayName: plugin.L("Slot"), PermissionCeiling: []string{integrationhost.PermStatusWrite},
		MaxChildren: 1, MaxPayloadBytes: 4096, CallTimeoutSeconds: 5, MaxConcurrentCalls: 2,
	}}
	const childID = "child-ext"
	parent := &integrationManager{
		st: st, pluginID: parentManifest.ID, manifest: parentManifest, hasManifest: true,
		permissions: []string{integrationhost.PermStatusWrite},
	}
	// The child's boot generation declares no extension, so startup leaves it unwired.
	child := &integrationManager{
		st: st, pluginID: childID, lifecycle: integrationLifecycle(st),
		artifact: integrationhost.Artifact{PluginID: childID, VerifiedSHA256: "boot"},
	}
	workers := map[string]*integrationManager{parent.pluginID: parent, childID: child}
	if err := wireIntegrationExtensions(ctx, st, []string{parent.pluginID, childID}, workers, slog.Default()); err != nil {
		t.Fatal(err)
	}
	if child.extensionBroker != nil {
		t.Fatal("child without extension declarations was wired at boot")
	}

	var doc map[string]any
	if err := json.Unmarshal(fixture, &doc); err != nil {
		t.Fatal(err)
	}
	doc["id"] = childID
	doc["extends"] = []map[string]any{{
		"parentPluginID": parent.pluginID, "extensionPointID": "slot", "interface": "beamfall.media.slot",
		"interfaceVersion": "1.5.0", "requestedPermissions": []string{integrationhost.PermStatusWrite},
	}}
	childRaw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("child worker v2")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	objectPath := filepath.Join(st.IntegrationArtifactRoot(), "sha256", digest)
	if err := os.MkdirAll(filepath.Dir(objectPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(objectPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(integrationhost.VerifiedUpdateManifestPath(objectPath), childRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.SetIntegrationWorker(ctx, store.IntegrationWorkerRow{
		PluginID: childID, Version: "2.0", State: "installed", ArtifactSHA256: digest,
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	ready, err := child.reloadArtifact(ctx, digest)
	if err != nil || !ready {
		t.Fatalf("reloadArtifact ready=%v err=%v", ready, err)
	}
	if child.extensionBroker == nil || child.attenuatedGrant == nil {
		t.Fatal("updated child generation launches without extension wiring from its new manifest")
	}
	bindings, err := parent.deps.Extensions.ListExtensions(ctx, parent.pluginID)
	if err != nil || len(bindings) != 1 || bindings[0].ChildPluginID != childID {
		t.Fatalf("parent bindings = %+v (err=%v), want %s", bindings, err, childID)
	}
}

func extensionTestManifests(t *testing.T, parentID, childID string) (plugin.PackageManifest, []byte, []byte) {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("..", "plugin", "testdata", "package-integration.json")) // #nosec G304 -- fixed test fixture path.
	if err != nil {
		t.Fatal(err)
	}
	parentManifest, err := plugin.ParsePackageManifest(fixture)
	if err != nil {
		t.Fatal(err)
	}
	parentManifest.ID = parentID
	parentManifest.ExtensionPoints = []plugin.ExtensionPointSpec{{
		ID: "slot", Interface: "beamfall.media.slot", APIFloor: "1.0.0", APICeiling: "2.0.0",
		DisplayName: plugin.L("Slot"), PermissionCeiling: []string{integrationhost.PermStatusWrite},
		MaxChildren: 1, MaxPayloadBytes: 4096, CallTimeoutSeconds: 5, MaxConcurrentCalls: 2,
	}}
	var doc map[string]any
	if err := json.Unmarshal(fixture, &doc); err != nil {
		t.Fatal(err)
	}
	doc["id"] = childID
	plain, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	doc["extends"] = []map[string]any{{
		"parentPluginID": parentID, "extensionPointID": "slot", "interface": "beamfall.media.slot",
		"interfaceVersion": "1.5.0", "requestedPermissions": []string{integrationhost.PermStatusWrite},
	}}
	extending, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return parentManifest, extending, plain
}

func TestIntegrationWorkerRewireRemovesDroppedExtensionBindings(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	const childID = "child-ext"
	parentManifest, extendingRaw, plainRaw := extensionTestManifests(t, "parent-ext", childID)
	childManifest, err := plugin.ParsePackageManifest(extendingRaw)
	if err != nil {
		t.Fatal(err)
	}
	parent := &integrationManager{
		st: st, pluginID: parentManifest.ID, manifest: parentManifest, hasManifest: true,
		permissions: []string{integrationhost.PermStatusWrite},
	}
	child := &integrationManager{
		st: st, pluginID: childID, lifecycle: integrationLifecycle(st), manifest: childManifest, hasManifest: true,
		permissions: []string{integrationhost.PermStatusWrite},
		artifact:    integrationhost.Artifact{PluginID: childID, VerifiedSHA256: "boot"},
	}
	workers := map[string]*integrationManager{parent.pluginID: parent, childID: child}
	if err := wireIntegrationExtensions(ctx, st, []string{parent.pluginID, childID}, workers, slog.Default()); err != nil {
		t.Fatal(err)
	}
	if bindings, err := parent.deps.Extensions.ListExtensions(ctx, parent.pluginID); err != nil || len(bindings) != 1 {
		t.Fatalf("boot bindings = %+v (err=%v), want the child", bindings, err)
	}

	content := []byte("child worker v2")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	objectPath := filepath.Join(st.IntegrationArtifactRoot(), "sha256", digest)
	if err := os.MkdirAll(filepath.Dir(objectPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(objectPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(integrationhost.VerifiedUpdateManifestPath(objectPath), plainRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.SetIntegrationWorker(ctx, store.IntegrationWorkerRow{
		PluginID: childID, Version: "2.0", State: "installed", ArtifactSHA256: digest,
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if ready, err := child.reloadArtifact(ctx, digest); err != nil || !ready {
		t.Fatalf("reloadArtifact ready=%v err=%v", ready, err)
	}
	bindings, err := parent.deps.Extensions.ListExtensions(ctx, parent.pluginID)
	if err != nil || len(bindings) != 0 {
		t.Fatalf("parent bindings after the child dropped its extension = %+v (err=%v), want none", bindings, err)
	}
}

func TestIntegrationWorkerParentFirstLaunchReadmitsHeldChild(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	const childID = "child-ext"
	parentManifest, extendingRaw, _ := extensionTestManifests(t, "parent-ext", childID)
	childManifest, err := plugin.ParsePackageManifest(extendingRaw)
	if err != nil {
		t.Fatal(err)
	}
	// The parent is held at boot; its deferred build yields its manifest.
	parent := &integrationManager{st: st, pluginID: parentManifest.ID}
	parent.build = func(context.Context) (*integrationManager, error) {
		return &integrationManager{
			manifest: parentManifest, hasManifest: true,
			permissions: []string{integrationhost.PermStatusWrite},
			artifact:    integrationhost.Artifact{PluginID: parentManifest.ID, VerifiedSHA256: "parent"},
		}, nil
	}
	child := &integrationManager{
		st: st, pluginID: childID, manifest: childManifest, hasManifest: true,
		permissions: []string{integrationhost.PermStatusWrite},
		artifact:    integrationhost.Artifact{PluginID: childID, VerifiedSHA256: "child"},
	}
	if err := st.SetIntegrationWorker(ctx, store.IntegrationWorkerRow{
		PluginID: childID, Version: "1.0", State: "installed", ArtifactSHA256: "child",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	workers := map[string]*integrationManager{parent.pluginID: parent, childID: child}
	if err := wireIntegrationExtensions(ctx, st, []string{parent.pluginID, childID}, workers, slog.Default()); err != nil {
		t.Fatal(err)
	}
	if row, _, err := st.IntegrationWorker(ctx, childID); err != nil || row.State != "failed" {
		t.Fatalf("child row at boot = %+v (err=%v), want quarantined for the held parent", row, err)
	}

	if ready, err := parent.completeDeferredBuild(ctx); err != nil || !ready {
		t.Fatalf("parent first launch ready=%v err=%v", ready, err)
	}
	row, _, err := st.IntegrationWorker(ctx, childID)
	if err != nil || row.State != "installed" || row.LastError != "" {
		t.Fatalf("child row after parent launch = %+v (err=%v), want re-admitted", row, err)
	}
	if workers[childID] != child || !child.buildPending() {
		t.Fatal("held child is not supervised as a deferred worker")
	}
	bindings, err := parent.deps.Extensions.ListExtensions(ctx, parent.pluginID)
	if err != nil || len(bindings) != 1 || bindings[0].ChildPluginID != childID {
		t.Fatalf("parent bindings = %+v (err=%v), want %s", bindings, err, childID)
	}
}
