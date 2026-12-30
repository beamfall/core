//go:build unix

package graph

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/mediahttp"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playback/sessiontest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

func TestRevokeDeviceAbortsTranscodeAfterSessionRenewal(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	ctx := t.Context()
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)

	src := filepath.Join(t.TempDir(), "source.mp4")
	if err := os.WriteFile(src, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: src, Title: "Revoke renewal fixture", Container: "mp4",
		Codec: "h264", Class: store.MediaClassVideo, ContentFingerprint: "revoke-renewal",
		DurationSecondsHint: 120, VideoWidthHint: 1280, VideoHeightHint: 720,
	})
	if err != nil {
		t.Fatal(err)
	}

	release := make(chan struct{})
	encoder := &profileSwitchEncoder{entered: make(chan struct{}), release: release}
	unblock := func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}
	defer unblock()

	sessions := sessiontest.New(t, encoder, t.TempDir(), nil)
	h.SetTranscodeTerminator(sessions)
	tokens := streamtoken.NewService([]byte("revoke-renewal-test-key"), nil)
	mediaHandler := mediahttp.NewHandler(st, h.auth, tokens, nil, sessions)

	oldScope, err := h.auth.Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	grant, err := tokens.Issue(ctx, streamtoken.Grant{
		Target:    streamtoken.TargetMediaHLS,
		MediaID:   media.ID,
		SessionID: oldScope.SessionID,
		ProfileID: oldScope.ProfileID,
		DeviceID:  oldScope.DeviceID,
		ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	mediaHandler.HLS(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/media/hls/"+grant+"/720p/init.mp4", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("HLS status = %d, want 200 (%q)", rec.Code, rec.Body.String())
	}
	select {
	case <-encoder.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("encoder did not enter its output latch")
	}

	// Renewing the device session deletes session-default and its stream_token_ledger rows,
	// leaving the running HLS transcode attached only by device ID.
	if _, err := st.RenewDeviceSession(ctx, oldScope.DeviceID, "session-renewed", store.SeedSessionExpiry.Add(24*time.Hour)); err != nil {
		t.Fatalf("RenewDeviceSession: %v", err)
	}

	adminScope, err := h.auth.Scope(ctx, "session-manager")
	if err != nil {
		t.Fatal(err)
	}
	revoked := make(chan RevokeDeviceResult, 1)
	revokeErr := make(chan error, 1)
	go func() {
		res, err := h.revokeDevice(ctx, adminScope, request{Variables: map[string]any{"deviceID": string(oldScope.DeviceID)}})
		if err != nil {
			revokeErr <- err
			return
		}
		revoked <- res
	}()

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !encoder.child.StopRequested() {
		select {
		case err := <-revokeErr:
			t.Fatalf("revokeDevice returned error before stopping encoder: %v", err)
		case res := <-revoked:
			t.Fatalf("revokeDevice returned %+v before stopping encoder", res)
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("encoder was not stopped by revokeDevice after session renewal")
		}
	}

	unblock()
	select {
	case err := <-revokeErr:
		t.Fatalf("revokeDevice: %v", err)
	case res := <-revoked:
		if res.DeviceID != string(oldScope.DeviceID) || res.TranscodesAborted != 1 {
			t.Fatalf("revokeDevice = %+v, want DeviceID=%s TranscodesAborted=1", res, oldScope.DeviceID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("revokeDevice did not finish after encoder exited")
	}
}

func TestRevokeAllDevicesRetriesSessionOnlyTranscodeAfterLookupFailure(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	ctx := t.Context()
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	admin, err := h.auth.Scope(ctx, "session-manager")
	if err != nil {
		t.Fatal(err)
	}
	const deviceID store.DeviceID = "device-tv"
	key := playback.SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	ids, err := st.DeviceTranscodeSessionIDs(ctx, deviceID)
	if err != nil || !slices.Contains(ids, key.SessionID) {
		t.Fatalf("session lookup fixture = %v, %v", ids, err)
	}
	src := filepath.Join(t.TempDir(), "source.mp4")
	if err := os.WriteFile(src, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	exit := make(chan struct{})
	encoder := &profileSwitchEncoder{entered: make(chan struct{}), release: exit}
	sessions := sessiontest.New(t, encoder, t.TempDir(), nil)
	release := sync.OnceFunc(func() { close(exit) })
	defer release()
	h.SetTranscodeTerminator(sessions)
	// Start playback without a device binding so only the resolved session ID
	// can identify this encoder.
	artifact, err := sessions.LiveArtifactShaped(ctx, key, src, 120, 1280, 720, false, false,
		playback.LadderCapsFromGrant(streamtoken.Grant{}), playback.VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil,
		playback.StreamShape{}, playback.PriorityNormal, "720p/init.mp4")
	if err != nil {
		t.Fatal(err)
	}
	artifact.Release()
	select {
	case <-encoder.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("encoder did not reach its exit latch")
	}
	release()

	var lookupCtx context.Context
	var attempts, audits int
	h.deviceTranscodeSessionIDs = func(ctx context.Context, id store.DeviceID) ([]store.SessionID, error) {
		if id == deviceID {
			attempts++
			if attempts == 1 {
				lookupCtx = ctx
				failed, cancel := context.WithCancel(ctx)
				cancel()
				return st.DeviceTranscodeSessionIDs(failed, id)
			}
		}
		return st.DeviceTranscodeSessionIDs(ctx, id)
	}
	h.mutationAuditAppend = func(ctx context.Context, entry store.ActivityEntry) error {
		if entry.Action == store.ActivityDeviceRevoke && entry.TargetID == string(deviceID) {
			audits++
			_, hasDeadline := ctx.Deadline()
			if lookupCtx == nil || lookupCtx.Err() != context.Canceled || ctx.Err() != nil || !hasDeadline {
				t.Error("revoke audit did not get a fresh context after lookup")
			}
		}
		return st.AppendActivity(ctx, entry)
	}
	if _, err := h.revokeAllDevices(ctx, admin); !errors.Is(err, context.Canceled) {
		t.Fatalf("first revoke error = %v, want canceled lookup", err)
	}
	device, err := st.Device(ctx, deviceID)
	if err != nil || !device.Revoked || encoder.child.StopRequested() || audits != 1 {
		t.Fatalf("after lookup failure: revoked = %t, error = %v, stop requested = %t, audits = %d",
			device.Revoked, err, encoder.child.StopRequested(), audits)
	}

	result, err := h.revokeAllDevices(ctx, admin)
	if want := (RevokeAllDevicesResult{TranscodesAborted: 1}); err != nil || result != want || attempts != 2 || audits != 1 {
		t.Fatalf("retry = %+v, %v, attempts = %d, audits = %d, want %+v, 2 attempts and 1 audit", result, err, attempts, audits, want)
	}
	if !encoder.child.StopRequested() {
		t.Fatal("retry left the session-only encoder running")
	}
}

type revokeAllEncoders map[string]*profileSwitchEncoder

func (e revokeAllEncoders) StartHLS(ctx context.Context, src, dir string, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	encoder := e[src]
	if encoder == nil {
		return nil, errors.New("unexpected transcode source")
	}
	return encoder.StartHLS(ctx, src, dir, rendition)
}

func (e revokeAllEncoders) StartHLSSegments(ctx context.Context, src, dir string, _, _ int, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return e.StartHLS(ctx, src, dir, rendition)
}

func TestRevokeAllDevicesSignalsBeforeAuditAndDrainsTeardowns(t *testing.T) {
	for _, name := range []string{"success", "later revoke fails"} {
		t.Run(name, func(t *testing.T) {
			st := storetest.Open(t)
			h := newTestHandlerWithStore(st)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			enrollRevokeAllDevice(t, st, "device-first", "A", "session-first")
			failLater := name == "later revoke fails"
			if failLater {
				enrollRevokeAllDevice(t, st, "device-tail", "Z", "session-tail")
			}
			admin, err := h.auth.Scope(ctx, "session-manager")
			if err != nil {
				t.Fatal(err)
			}

			encoders := make(revokeAllEncoders)
			sessions := sessiontest.New(t, encoders, t.TempDir(), nil)
			sessions.SetTranscodeCap(4)
			h.SetTranscodeTerminator(sessions)
			tokens := streamtoken.NewService([]byte("revoke-all-test-key"), nil)
			mediaHandler := mediahttp.NewHandler(st, h.auth, tokens, nil, sessions)
			players := []struct {
				deviceID  store.DeviceID
				sessionID store.SessionID
				child     *ffmpeg.HLSProcess
				release   func()
			}{
				{deviceID: "device-first", sessionID: "session-first"},
				{deviceID: "device-tv", sessionID: "session-default"},
			}
			for i := range players {
				player := &players[i]
				src := filepath.Join(t.TempDir(), "source.mp4")
				if err := os.WriteFile(src, []byte(player.sessionID), 0o600); err != nil {
					t.Fatal(err)
				}
				media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
					LibraryID: "library-local", Path: src, Title: "Revoke all fixture", Container: "mp4",
					Codec: "h264", Class: store.MediaClassVideo, ContentFingerprint: string(player.sessionID),
					DurationSecondsHint: 120, VideoWidthHint: 1280, VideoHeightHint: 720,
				})
				if err != nil {
					t.Fatal(err)
				}
				exit := make(chan struct{})
				player.release = sync.OnceFunc(func() { close(exit) })
				defer player.release()
				encoder := &profileSwitchEncoder{entered: make(chan struct{}), release: exit}
				encoders[src] = encoder
				grant, err := tokens.Issue(ctx, streamtoken.Grant{
					Target: streamtoken.TargetMediaHLS, MediaID: media.ID, SessionID: player.sessionID,
					ProfileID: "profile-default", DeviceID: player.deviceID, ExpiresAt: time.Now().Add(time.Hour),
				})
				if err != nil {
					t.Fatal(err)
				}
				rec := httptest.NewRecorder()
				mediaHandler.HLS(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/media/hls/"+grant+"/720p/init.mp4", nil))
				if rec.Code != http.StatusOK {
					t.Fatalf("%s HLS status = %d, want 200 (%q)", player.deviceID, rec.Code, rec.Body.String())
				}
				select {
				case <-encoder.entered:
				case <-time.After(5 * time.Second):
					t.Fatalf("%s encoder did not enter its exit latch", player.deviceID)
				}
				player.child = encoder.child
			}
			first, second := players[0], players[1]
			// The first encoder must be found by device ID. The second matches
			// both device and session and must be counted once.
			const renewedID store.SessionID = "session-first-renewed"
			renewed, err := st.RenewDeviceSession(ctx, first.deviceID, renewedID, store.SeedSessionExpiry.Add(24*time.Hour))
			if err != nil || renewed.ID != renewedID {
				t.Fatalf("first session renewal = %q, %v, want %q", renewed.ID, err, renewedID)
			}

			type auditObservation struct {
				target                      string
				firstStopped, secondStopped bool
				err                         error
			}
			audited := make(chan auditObservation, len(players)+1)
			h.mutationAuditAppend = func(auditCtx context.Context, entry store.ActivityEntry) error {
				observation := auditObservation{
					target:       entry.TargetID,
					firstStopped: first.child.StopRequested(), secondStopped: second.child.StopRequested(),
				}
				observation.err = st.AppendActivity(auditCtx, entry)
				if entry.TargetID == string(second.deviceID) && failLater {
					cancel()
				}
				audited <- observation
				return observation.err
			}
			done := make(chan struct{})
			var result RevokeAllDevicesResult
			var revokeErr error
			go func() {
				defer close(done)
				result, revokeErr = h.revokeAllDevices(ctx, admin)
			}()
			defer func() {
				cancel()
				first.release()
				second.release()
				<-done
			}()

			for i, player := range players {
				select {
				case audit := <-audited:
					if audit.target != string(player.deviceID) || audit.err != nil || !audit.firstStopped || audit.secondStopped != (i == 1) {
						t.Fatalf("audit for %s did not observe the expected stop signals: %+v", player.deviceID, audit)
					}
				case <-done:
					t.Fatalf("revokeAllDevices returned before %s audit: %+v, %v", player.deviceID, result, revokeErr)
				case <-time.After(5 * time.Second):
					t.Fatalf("audit for %s blocked on encoder exit", player.deviceID)
				}
			}
			// Alternate which exit remains held so omitting either join fails.
			released, held := first, second
			if failLater {
				released, held = second, first
			}
			released.release()
			select {
			case <-done:
				t.Fatalf("revokeAllDevices returned before %s encoder exit: %+v, %v", held.deviceID, result, revokeErr)
			case <-time.After(50 * time.Millisecond):
			}
			held.release()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("revokeAllDevices did not finish after both encoder exits")
			}
			if failLater {
				if !errors.Is(revokeErr, context.Canceled) {
					t.Fatalf("revokeAllDevices error = %v, want context cancellation at the final device", revokeErr)
				}
				device, err := st.Device(t.Context(), "device-tail")
				if err != nil || device.Revoked {
					t.Fatalf("last device revoked = %v, err = %v", device.Revoked, err)
				}
			} else if want := (RevokeAllDevicesResult{RevokedCount: 2, TranscodesAborted: 2}); revokeErr != nil || result != want {
				t.Fatalf("revokeAllDevices = %+v, %v, want %+v", result, revokeErr, want)
			}
		})
	}
}
