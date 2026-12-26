package graph

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/rand"
	"encoding/base64"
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

// afterFirstRunner calls after once, right after the first job it ran
// returned and before the caller reads that job's result.
type afterFirstRunner struct {
	JobRunner
	done  bool
	after func()
}

func (r *afterFirstRunner) RunOne(ctx context.Context, classes []store.JobClass, now time.Time) (store.Job, error) {
	job, err := r.JobRunner.RunOne(ctx, classes, now)
	if err == nil && !r.done {
		r.done = true
		r.after()
	}
	return job, err
}

// TestSynchronousOfflinePackReadsItsOwnResultAfterALaterPackSealed completes
// the TV's job, then runs a whole phone request for the same target before
// the TV reads its result. The phone's pack is then the Profile's newest for
// that target; the TV must still answer with the pack its own job built
// (CORE-3117).
func TestSynchronousOfflinePackReadsItsOwnResultAfterALaterPackSealed(t *testing.T) {
	handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
	registerOfflinePackSyncDevice(t, svc, "device-phone")
	registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
	})
	var (
		phone    OfflinePackInfo
		phoneErr error
	)
	runner := &afterFirstRunner{JobRunner: registry}
	runner.after = func() {
		time.Sleep(5 * time.Millisecond) // a later creation time than the TV's pack
		phone, phoneErr = handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-phone"), offlinePackSyncRequest())
	}
	handler.SetJobRunner(runner)
	tv, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-tv"), offlinePackSyncRequest())
	if err != nil || phoneErr != nil {
		t.Fatalf("tv error %v, phone error %v", err, phoneErr)
	}
	if phone.ID == "" || tv.ID == phone.ID {
		t.Fatalf("tv pack %q, phone pack %q; want two packs", tv.ID, phone.ID)
	}
	for id, device := range map[string]store.DeviceID{tv.ID: "device-tv", phone.ID: "device-phone"} {
		pack, err := svc.Pack(t.Context(), store.OfflinePackID(id), "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		if pack.DeviceID != device {
			t.Fatalf("pack %s is bound to %q; want %q", id, pack.DeviceID, device)
		}
	}
}

// TestSynchronousOfflinePackWaitStopsWhenTheRequestIsCancelled cancels a
// request while its job is building on another worker. The wait returns the
// context error at once rather than polling until the job ends.
func TestSynchronousOfflinePackWaitStopsWhenTheRequestIsCancelled(t *testing.T) {
	handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
	runner := &idleSignalRunner{JobRunner: registry, idle: make(chan struct{})}
	handler.SetJobRunner(runner)
	building, release := make(chan struct{}), make(chan struct{})
	registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		close(building)
		<-release
		return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
	})
	worker := make(chan error, 1)
	go func() {
		_, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-tv"), offlinePackSyncRequest())
		worker <- err
	}()
	<-building
	ctx, cancel := context.WithCancel(t.Context())
	waiter := make(chan error, 1)
	go func() {
		_, err := handler.createOfflinePack(ctx, offlinePackSyncScope("device-tv"), offlinePackSyncRequest())
		waiter <- err
	}()
	<-runner.idle
	cancel()
	select {
	case err := <-waiter:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled wait returned %v; want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled request kept waiting for the job")
	}
	close(release)
	if err := <-worker; err != nil {
		t.Fatalf("the building request failed after the other was cancelled: %v", err)
	}
}

// TestSynchronousOfflinePackHandsBackAHybridPack builds a v2 (hybrid wrap)
// pack on the synchronous path, the one a request without a quality takes.
// The returned pack is bound to the hybrid key's thumbprint, so the binding
// check must compare against that, not the P-256 KID (CORE-4781).
func TestSynchronousOfflinePackHandsBackAHybridPack(t *testing.T) {
	handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
	registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
	})
	private, err := hpke.MLKEM768P256().NewPrivateKey(bytes.Repeat([]byte{0x4d}, 32))
	if err != nil {
		t.Fatal(err)
	}
	hybrid := private.PublicKey().Bytes()
	classical := hybrid[len(hybrid)-65:]
	req := offlinePackSyncRequest()
	req.Variables["devicePublicKey"] = base64.RawURLEncoding.EncodeToString(classical)
	req.Variables["deviceAttestation"] = base64.RawURLEncoding.EncodeToString([]byte("attested"))
	req.Variables["wrapSuite"] = offlinepack.HybridWrapSuite
	req.Variables["hybridDevicePublicKey"] = base64.RawURLEncoding.EncodeToString(hybrid)

	info, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-tv"), req)
	if err != nil {
		t.Fatalf("createOfflinePack (hybrid, synchronous): %v", err)
	}
	pack, err := svc.Pack(t.Context(), store.OfflinePackID(info.ID), "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	kid, err := offlinepack.HybridDeviceKID(hybrid)
	if err != nil {
		t.Fatal(err)
	}
	if pack.DeviceKeyThumbprint != kid || len(pack.WrappedCEK) != offlinepack.HybridEnvelopeSize {
		t.Fatalf("pack binding = %q / %d bytes, want hybrid KID %q / %d bytes",
			pack.DeviceKeyThumbprint, len(pack.WrappedCEK), kid, offlinepack.HybridEnvelopeSize)
	}
}

// TestValidatePackWrapBindingDispatchesBySuite checks the synchronous binding
// helper against a real hybrid pack: it accepts the hybrid suite and KID, and
// rejects a classical request, a swapped thumbprint and a WrappedCEK that does
// not parse as the requested suite's envelope.
func TestValidatePackWrapBindingDispatchesBySuite(t *testing.T) {
	handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
	registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
	})
	private, err := hpke.MLKEM768P256().NewPrivateKey(bytes.Repeat([]byte{0x4d}, 32))
	if err != nil {
		t.Fatal(err)
	}
	hybrid := private.PublicKey().Bytes()
	classical := hybrid[len(hybrid)-65:]
	req := offlinePackSyncRequest()
	req.Variables["devicePublicKey"] = base64.RawURLEncoding.EncodeToString(classical)
	req.Variables["deviceAttestation"] = base64.RawURLEncoding.EncodeToString([]byte("attested"))
	req.Variables["wrapSuite"] = offlinepack.HybridWrapSuite
	req.Variables["hybridDevicePublicKey"] = base64.RawURLEncoding.EncodeToString(hybrid)
	info, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-tv"), req)
	if err != nil {
		t.Fatal(err)
	}
	pack, err := svc.Pack(t.Context(), store.OfflinePackID(info.ID), "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	build := offlinepack.BuildPackRequest{
		DevicePublicKey: classical, WrapSuite: offlinepack.HybridWrapSuite, HybridDevicePublicKey: hybrid,
	}
	if err := offlinepack.ValidatePackWrapBinding(build, pack); err != nil {
		t.Fatalf("hybrid pack rejected for its own hybrid request: %v", err)
	}
	if err := offlinepack.ValidatePackWrapBinding(offlinepack.BuildPackRequest{DevicePublicKey: classical}, pack); err == nil {
		t.Fatal("hybrid pack accepted for a classical request")
	}
	bad := pack
	bad.DeviceKeyThumbprint = "AAAA"
	if err := offlinepack.ValidatePackWrapBinding(build, bad); err == nil {
		t.Fatal("swapped thumbprint accepted")
	}
	bad = pack
	bad.WrappedCEK = bytes.Repeat([]byte{1}, offlinepack.BFKWEnvelopeSize)
	if err := offlinepack.ValidatePackWrapBinding(build, bad); err == nil {
		t.Fatal("classical-sized WrappedCEK accepted for the hybrid suite")
	}
}
