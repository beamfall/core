package graph

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/offlinepack"
	"github.com/beamfall/core/internal/store"
)

// offlinePackSyncScope is a viewer scope on one Device of profile-default.
func offlinePackSyncScope(device store.DeviceID) auth.Scope {
	return auth.Scope{
		SessionID: "session-default", DeviceID: device, DeviceRole: store.DeviceRoleViewer,
		ProfileID: "profile-default", Profile: store.ProfileAdult, AllLibraries: true,
	}
}

func offlinePackSyncRequest() request {
	return request{Variables: map[string]any{"targetKind": "media", "targetRef": "media-alpha"}}
}

// registerOfflinePackSyncDevice enrolls a second Device key, so packs for it
// seal to a different key than device-tv's.
func registerOfflinePackSyncDevice(t *testing.T, svc *offlinepack.Service, device string) {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterDeviceKey(t.Context(), device, key.PublicKey().Bytes(), []byte("attested")); err != nil {
		t.Fatal(err)
	}
}

// TestSynchronousOfflinePackOverlappingDevicesGetTheirOwnPack overlaps two
// synchronous requests for one target from two Devices: the second runs while
// the first one's job is mid-build. Each response must carry the pack its own
// job built, sealed to its own Device (CORE-3117).
func TestSynchronousOfflinePackOverlappingDevicesGetTheirOwnPack(t *testing.T) {
	handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
	registerOfflinePackSyncDevice(t, svc, "device-phone")
	var (
		nested   bool
		phone    OfflinePackInfo
		phoneErr error
	)
	registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		if !nested {
			nested = true
			phone, phoneErr = handler.createOfflinePack(ctx, offlinePackSyncScope("device-phone"), offlinePackSyncRequest())
		}
		return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
	})
	tv, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-tv"), offlinePackSyncRequest())
	if err != nil || phoneErr != nil {
		t.Fatalf("createOfflinePack: tv %v, phone %v", err, phoneErr)
	}
	if tv.ID == "" || tv.ID == phone.ID {
		t.Fatalf("pack IDs tv %q, phone %q; want two distinct packs", tv.ID, phone.ID)
	}
	for id, device := range map[string]store.DeviceID{tv.ID: "device-tv", phone.ID: "device-phone"} {
		pack, err := svc.Pack(t.Context(), store.OfflinePackID(id), "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		if pack.DeviceID != device {
			t.Fatalf("pack %s is bound to %q, want %q", id, pack.DeviceID, device)
		}
	}
}

// TestSynchronousOfflinePackFailedJobNeverBorrowsAnotherPack fails one
// Device's job after another Device's overlapping request sealed a pack for
// the same target. The failed request must report the failure, not hand back
// the other Device's pack.
func TestSynchronousOfflinePackFailedJobNeverBorrowsAnotherPack(t *testing.T) {
	handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
	registerOfflinePackSyncDevice(t, svc, "device-phone")
	var (
		outer    = true
		phoneErr error
	)
	registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		if !outer {
			return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
		}
		outer = false
		_, phoneErr = handler.createOfflinePack(ctx, offlinePackSyncScope("device-phone"), offlinePackSyncRequest())
		return jobs.Result{}, errors.New("build broke")
	})
	tv, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-tv"), offlinePackSyncRequest())
	if phoneErr != nil {
		t.Fatalf("phone createOfflinePack: %v", phoneErr)
	}
	if err == nil {
		t.Fatalf("failed job returned pack %q; want an error", tv.ID)
	}
	packs, err := svc.Packs(t.Context(), "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(packs) != 1 || packs[0].DeviceID != "device-phone" {
		t.Fatalf("packs = %+v; want only the phone's", packs)
	}
}

// idleSignalRunner reports, once, that a RunOne call found nothing runnable:
// the caller's job is then held by another worker.
type idleSignalRunner struct {
	JobRunner
	idle chan struct{}
	once sync.Once
}

func (r *idleSignalRunner) RunOne(ctx context.Context, classes []store.JobClass, now time.Time) (store.Job, error) {
	job, err := r.JobRunner.RunOne(ctx, classes, now)
	if errors.Is(err, store.ErrNoRunnableJob) {
		r.once.Do(func() { close(r.idle) })
	}
	return job, err
}

// TestSynchronousOfflinePackRepeatFromOneDeviceJoinsTheRunningJob repeats a
// request from the same Device while its job is building on another worker.
// The repeat waits for that job and returns its pack: one job, one pack.
func TestSynchronousOfflinePackRepeatFromOneDeviceJoinsTheRunningJob(t *testing.T) {
	handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
	runner := &idleSignalRunner{JobRunner: registry, idle: make(chan struct{})}
	handler.SetJobRunner(runner)
	building := make(chan struct{})
	registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		close(building)
		<-runner.idle
		return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
	})
	type result struct {
		info OfflinePackInfo
		err  error
	}
	results := make(chan result, 2)
	create := func() {
		info, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-tv"), offlinePackSyncRequest())
		results <- result{info, err}
	}
	go create()
	<-building
	go create()
	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("createOfflinePack: %v, %v", first.err, second.err)
	}
	if first.info.ID == "" || first.info.ID != second.info.ID {
		t.Fatalf("pack IDs %q and %q; want the one joined pack", first.info.ID, second.info.ID)
	}
	if packs, err := svc.Packs(t.Context(), "profile-default"); err != nil || len(packs) != 1 {
		t.Fatalf("packs = %d (%v); want 1", len(packs), err)
	}
}

// TestOfflinePackSyncDedupeKeySeparatesWhatChangesThePack pins the inputs
// whose packs differ: no two of them may join one synchronous job.
func TestOfflinePackSyncDedupeKeySeparatesWhatChangesThePack(t *testing.T) {
	scope := offlinePackSyncScope("device-tv")
	base := offlinepack.BuildPackRequest{TargetKind: "media", TargetRef: "media-alpha", DevicePublicKey: []byte{1}}
	otherKey, versioned, parts, otherTarget := base, base, base, base
	otherKey.DevicePublicKey = []byte{2}
	versioned.SelectedVersions = map[store.MediaID]string{"media-alpha": "Theatrical"}
	parts.ManifestParts = true
	otherTarget.TargetRef = "media-beta"
	otherProfile := scope
	otherProfile.ProfileID = "profile-managed"
	unrevealed, rebound, granted, libraries := scope, scope, scope, scope
	unrevealed.Revealed = !scope.Revealed
	rebound.PlayerBindingGeneration = scope.PlayerBindingGeneration + 1
	granted.GrantedMediaIDs = append([]store.MediaID{"media-granted"}, scope.GrantedMediaIDs...)
	libraries.AllLibraries = !scope.AllLibraries
	key := func(scope auth.Scope, build offlinepack.BuildPackRequest) string {
		t.Helper()
		got, err := offlinePackSyncDedupeKey(scope, build)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	keys := map[string]string{
		"base":          key(scope, base),
		"other device":  key(offlinePackSyncScope("device-phone"), base),
		"other key":     key(scope, otherKey),
		"versions":      key(scope, versioned),
		"parts":         key(scope, parts),
		"other target":  key(scope, otherTarget),
		"other profile": key(otherProfile, base),
		"unrevealed":    key(unrevealed, base),
		"rebound":       key(rebound, base),
		"granted":       key(granted, base),
		"libraries":     key(libraries, base),
		"background":    offlinePackQueueDedupeKey(scope, "media", "media-alpha", "", nil, false),
	}
	seen := map[string]string{}
	for name, key := range keys {
		if other, dup := seen[key]; dup {
			t.Fatalf("%s and %s share dedupe key %q", name, other, key)
		}
		seen[key] = name
	}
	reordered := scope
	reordered.LibraryIDs = []store.LibraryID{"library-b", "library-a"}
	scope.LibraryIDs = []store.LibraryID{"library-a", "library-b"}
	if key(reordered, base) != key(scope, base) {
		t.Fatal("Library order changed the dedupe key")
	}
	keys["base"] = key(scope, base)
	if again := key(scope, base); again != keys["base"] {
		t.Fatalf("same request keyed %q then %q", keys["base"], again)
	}
}
