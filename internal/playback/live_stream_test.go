package playback

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/serverrole"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

type fakeLiveStreamRegistrar struct {
	mediaID store.MediaID
	err     error
	calls   []LiveStreamRequest
	retired int
}

func TestLiveReadV1AttachedRoleCannotIssueProxyToken(t *testing.T) {
	service, scope := newTestService(t, "session-default")
	service.tokens.SetRole(serverrole.Attached)
	registrar := &fakeLiveStreamRegistrar{mediaID: "media-alpha"}
	service.SetLiveStreams(registrar)
	resp, err := service.Info(t.Context(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: audioProfile()})
	if !errors.Is(err, serverrole.ErrAttachedAuthorityRefused) || len(resp.Streams) != 0 {
		t.Fatalf("attached live playback = %+v, %v", resp, err)
	}
	if len(registrar.calls) != 0 {
		t.Fatalf("attached live playback resolved provider %d times", len(registrar.calls))
	}
}

func (f *fakeLiveStreamRegistrar) RegisterLiveStream(_ context.Context, req LiveStreamRequest) (LiveStreamRegistration, error) {
	f.calls = append(f.calls, req)
	return LiveStreamRegistration{MediaID: f.mediaID, Retire: func() { f.retired++ }}, f.err
}

func TestLivePlaybackUsesFilteredTargetMediaProxy(t *testing.T) {
	service, scope := newTestService(t, "session-default")
	registrar := &fakeLiveStreamRegistrar{mediaID: "media-alpha"}
	service.SetLiveStreams(registrar)

	resp, err := service.Info(t.Context(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: audioProfile()})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Decision != DecisionDirectPlay || resp.Reason != "" || len(resp.Streams) != 1 {
		t.Fatalf("live decision = %+v", resp)
	}
	if len(registrar.calls) != 1 || !registrar.calls[0].Filter.PlaybackGate || registrar.calls[0].MediaID != "media-alpha" || registrar.calls[0].ExpiresAt.IsZero() {
		t.Fatalf("registrar calls = %+v, want one playback-gated request", registrar.calls)
	}
	stream := resp.Streams[0]
	if stream.URL != "/api/media/proxy/"+stream.Token {
		t.Fatalf("stream URL = %q", stream.URL)
	}
	grant, err := service.tokens.Verify(stream.Token, streamtoken.TargetMediaProxy, scope)
	if err != nil || grant.MediaID != "media-alpha" {
		t.Fatalf("proxy grant = %+v, %v", grant, err)
	}
	// The Player Spec ref names the plugin that shaped the player by design
	// (ADR-0246 §4.3); here no plugin did. It is the only place a plugin
	// may be named, so scan the rest of the response.
	if resp.PlayerSpec.Ref.PluginID != "" {
		t.Fatalf("player spec ref names a plugin: %+v", resp.PlayerSpec.Ref)
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "playerSpec")
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"provider", "plugin", "locator", "origin"} {
		if strings.Contains(strings.ToLower(string(raw)), forbidden) {
			t.Fatalf("response discloses %q: %s", forbidden, raw)
		}
	}
	parts := strings.Split(stream.Token, ".")
	if len(parts) > 0 {
		decoded, decodeErr := base64.RawURLEncoding.DecodeString(parts[0])
		if decodeErr == nil {
			for _, forbidden := range []string{"provider", "plugin", "locator", "origin"} {
				if strings.Contains(strings.ToLower(string(decoded)), forbidden) {
					t.Fatalf("token discloses %q: %s", forbidden, decoded)
				}
			}
		}
	}
}

func TestLiveReadV1FailedTokenPublicationRetiresRegistration(t *testing.T) {
	service, scope := newTestService(t, "session-default")
	service.tokens = streamtoken.NewService(nil, service.now)
	registrar := &fakeLiveStreamRegistrar{mediaID: "media-alpha"}
	service.SetLiveStreams(registrar)
	resp, err := service.Info(t.Context(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: audioProfile()})
	if err == nil || len(resp.Streams) != 0 {
		t.Fatalf("failed token publication = %+v, %v", resp, err)
	}
	if len(registrar.calls) != 1 || registrar.retired != 1 {
		t.Fatalf("registrar calls=%d retired=%d, want 1/1", len(registrar.calls), registrar.retired)
	}
}

func TestLivePlaybackUnknownAndFailedSourcesFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantReason string
	}{
		{name: "not a live source", err: store.ErrLiveSourceNotFound, wantReason: "media-file-unavailable"},
		{name: "provider unavailable", err: errors.New("provider secret locator origin"), wantReason: ReasonLiveStreamUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, scope := newTestService(t, "session-default")
			service.SetLiveStreams(&fakeLiveStreamRegistrar{err: tc.err})
			resp, err := service.Info(t.Context(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: audioProfile()})
			if err != nil {
				t.Fatal(err)
			}
			if resp.Decision != DecisionUnavailable || resp.Reason != tc.wantReason || len(resp.Streams) != 0 {
				t.Fatalf("decision = %+v", resp)
			}
			raw, _ := json.Marshal(resp)
			for _, secret := range []string{"provider", "secret", "locator", "origin"} {
				if strings.Contains(string(raw), secret) {
					t.Fatalf("response leaked %q: %s", secret, raw)
				}
			}
		})
	}
}
