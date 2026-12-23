package playback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/livetune"
	"github.com/beamfall/core/internal/serverrole"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

type fakeLiveTuner struct {
	calls []livetune.Tune
	err   error
}

func (f *fakeLiveTuner) Tune(_ context.Context, req livetune.Tune) (livetune.Ticket, error) {
	f.calls = append(f.calls, req)
	if f.err != nil {
		return livetune.Ticket{}, f.err
	}
	return livetune.Ticket{Key: livetune.Key{MediaID: req.Tuning.MediaID, Rendition: req.Rendition}}, nil
}

// liveTestMedia ingests one Live Source into a new live Library granted to
// scope's Profile and returns its Media with the scope re-read to see it.
func liveTestMedia(t *testing.T, service *Service, scope auth.Scope) (store.MediaID, auth.Scope) {
	t.Helper()
	ctx := context.Background()
	library, err := service.store.CreateLibrary(ctx, "Live", false, "live-plugin", scope.ProfileID)
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	sources := []livesource.Source{{Key: "k7", Number: "7", Title: "Seven", Locator: "tuner-a/7", MaxTunes: 2}}
	if _, err := service.store.ReplaceLiveLineup(ctx, library.ID, sources, nil, livesource.RollingWindow(time.Unix(100, 0).UTC())); err != nil {
		t.Fatalf("ReplaceLiveLineup: %v", err)
	}
	live, err := service.store.LiveSources(ctx, store.LibraryFilter{AllLibraries: true, Revealed: true}, library.ID)
	if err != nil || len(live) != 1 {
		t.Fatalf("LiveSources = %v, %v", live, err)
	}
	scope, err = auth.NewService(service.store).Scope(ctx, scope.SessionID)
	if err != nil {
		t.Fatalf("Scope: %v", err)
	}
	return live[0].MediaID, scope
}

func TestInfoTunesLiveSourceAsLiveHLS(t *testing.T) {
	service, scope := newTestService(t, "session-default")
	tuner := &fakeLiveTuner{}
	service.SetLiveTuner(tuner)
	mediaID, scope := liveTestMedia(t, service, scope)

	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264", "aac"}}})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != DecisionTranscode || len(resp.Streams) != 1 {
		t.Fatalf("Decision = %q with %d streams, want one transcode stream", resp.Decision, len(resp.Streams))
	}
	stream := resp.Streams[0]
	if stream.Kind != "hls" || stream.URL != livetune.PlaylistPath(stream.Token, livetune.RenditionH264) {
		t.Fatalf("stream = %+v, want the live H.264 playlist", stream)
	}
	grant, err := service.tokens.Verify(stream.Token, streamtoken.TargetMediaLive, scope)
	if err != nil || grant.MediaID != mediaID || grant.SessionID != scope.SessionID || grant.LiveRendition() != string(livetune.RenditionH264) {
		t.Fatalf("live token grant = %+v, %v", grant, err)
	}
	if len(tuner.calls) != 1 {
		t.Fatalf("tune calls = %d, want 1", len(tuner.calls))
	}
	call := tuner.calls[0]
	if call.Tuning.Locator != "tuner-a/7" || call.Tuning.MaxTunes != 2 || call.Viewer != string(scope.SessionID) || call.Rendition != livetune.RenditionH264 {
		t.Fatalf("tune = %+v", call)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "tuner-a") {
		t.Fatalf("response leaks the locator: %s", raw)
	}
}

func TestInfoReportsTypedRefusalOverLiveTuneLimit(t *testing.T) {
	service, scope := newTestService(t, "session-default")
	service.SetLiveTuner(&fakeLiveTuner{err: fmt.Errorf("tune: %w", &livetune.TuneLimitError{LibraryID: "library-live", Limit: 2})})
	mediaID, scope := liveTestMedia(t, service, scope)

	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}}})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != DecisionUnavailable || resp.Reason != ReasonLiveTuneLimit || len(resp.Streams) != 0 {
		t.Fatalf("Decision = %q reason %q streams %d, want unavailable %q", resp.Decision, resp.Reason, len(resp.Streams), ReasonLiveTuneLimit)
	}
}

func TestInfoKeepsLiveSourceUnavailableWithoutTuner(t *testing.T) {
	service, scope := newTestService(t, "session-default")
	mediaID, scope := liveTestMedia(t, service, scope)
	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}}})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != DecisionUnavailable {
		t.Fatalf("Decision = %q, want unavailable", resp.Decision)
	}
}

func TestLiveRenditionRemuxesOnlyKnownH264(t *testing.T) {
	h264 := CapabilityProfile{DirectCodecs: []string{"h264"}}
	if got := liveRendition(store.Media{Codec: "h264"}, h264, quirkOverlay{}); got != livetune.RenditionRemux {
		t.Fatalf("h264 source = %q, want remux", got)
	}
	if got := liveRendition(store.Media{}, h264, quirkOverlay{}); got != livetune.RenditionH264 {
		t.Fatalf("unknown source codec = %q, want h264 transcode", got)
	}
	if got := liveRendition(store.Media{Codec: "h264"}, CapabilityProfile{DirectCodecs: []string{"hevc"}}, quirkOverlay{}); got != livetune.RenditionH264 {
		t.Fatalf("client without h264 = %q, want h264 transcode", got)
	}
}

// CORE-4891: live audio follows the on-demand E-AC-3 target rule.
func TestLiveRenditionKeepsSurroundForEAC3Clients(t *testing.T) {
	surround := CapabilityProfile{DirectCodecs: []string{"h264"}, AudioCodecs: []AudioCodecCap{{Codec: "aac", MaxChannels: 2}, {Codec: "eac3", MaxChannels: 6}}}
	h264Source := store.Media{Codec: "h264"}
	cases := []struct {
		name    string
		media   store.Media
		profile CapabilityProfile
		ov      quirkOverlay
		want    livetune.Rendition
	}{
		{"remux surround", h264Source, surround, quirkOverlay{}, livetune.RenditionRemuxSurround},
		{"transcode surround", store.Media{}, surround, quirkOverlay{}, livetune.RenditionH264Surround},
		{"uncapped eac3", h264Source, CapabilityProfile{DirectCodecs: []string{"h264"}, AudioCodecs: []AudioCodecCap{{Codec: "E-AC-3"}}}, quirkOverlay{}, livetune.RenditionRemuxSurround},
		{"stereo-only client", h264Source, CapabilityProfile{DirectCodecs: []string{"h264"}, AudioCodecs: []AudioCodecCap{{Codec: "aac", MaxChannels: 2}}}, quirkOverlay{}, livetune.RenditionRemux},
		{"eac3 capped at stereo", h264Source, CapabilityProfile{DirectCodecs: []string{"h264"}, AudioCodecs: []AudioCodecCap{{Codec: "eac3", MaxChannels: 2}}}, quirkOverlay{}, livetune.RenditionRemux},
		{"stereo downstream", h264Source, func() CapabilityProfile { p := surround; p.DownstreamAudio = "stereo"; return p }(), quirkOverlay{}, livetune.RenditionRemux},
		{"quirk denies eac3", store.Media{}, surround, quirkOverlay{DenyAudioCodecs: []string{"eac3"}}, livetune.RenditionH264},
		{"quirk caps channels", h264Source, surround, quirkOverlay{MaxAudioChannels: 2}, livetune.RenditionRemux},
		{"quirk cap of six", h264Source, surround, quirkOverlay{MaxAudioChannels: 6}, livetune.RenditionRemuxSurround},
	}
	for _, tc := range cases {
		if got := liveRendition(tc.media, tc.profile, tc.ov); got != tc.want {
			t.Errorf("%s: rendition = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestLiveVerdictFollowsVideoHandling(t *testing.T) {
	for rendition, want := range map[livetune.Rendition]Decision{
		livetune.RenditionRemux:         DecisionDirectStream,
		livetune.RenditionRemuxSurround: DecisionDirectStream,
		livetune.RenditionH264:          DecisionTranscode,
		livetune.RenditionH264Surround:  DecisionTranscode,
	} {
		if got := liveVerdict(rendition); got != want {
			t.Errorf("liveVerdict(%q) = %q, want %q", rendition, got, want)
		}
	}
}

func TestInfoTunesSurroundRenditionForEAC3Client(t *testing.T) {
	service, scope := newTestService(t, "session-default")
	tuner := &fakeLiveTuner{}
	service.SetLiveTuner(tuner)
	mediaID, scope := liveTestMedia(t, service, scope)

	profile := CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264", "aac"}, AudioCodecs: []AudioCodecCap{{Codec: "aac", MaxChannels: 2}, {Codec: "eac3", MaxChannels: 6}}}
	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: profile})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != DecisionTranscode || len(resp.Streams) != 1 {
		t.Fatalf("Decision = %q with %d streams, want one transcode stream", resp.Decision, len(resp.Streams))
	}
	stream := resp.Streams[0]
	if stream.URL != livetune.PlaylistPath(stream.Token, livetune.RenditionH264Surround) {
		t.Fatalf("stream URL = %q, want the surround H.264 playlist", stream.URL)
	}
	grant, err := service.tokens.Verify(stream.Token, streamtoken.TargetMediaLive, scope)
	if err != nil || grant.LiveRendition() != string(livetune.RenditionH264Surround) {
		t.Fatalf("live token grant = %+v, %v", grant, err)
	}
	if len(tuner.calls) != 1 || tuner.calls[0].Rendition != livetune.RenditionH264Surround {
		t.Fatalf("tune calls = %+v, want one surround tune", tuner.calls)
	}
}

// With both the tuner and the proxy passthrough wired, a Live Source tunes:
// ADR-0244 D4 has no tee, so the passthrough never sees a live Media.
func TestInfoPrefersLiveTunerOverProxyPassthrough(t *testing.T) {
	service, scope := newTestService(t, "session-default")
	tuner := &fakeLiveTuner{}
	service.SetLiveTuner(tuner)
	registrar := &fakeLiveStreamRegistrar{}
	service.SetLiveStreams(registrar)
	mediaID, scope := liveTestMedia(t, service, scope)
	registrar.mediaID = mediaID
	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264", "aac"}}})
	if err != nil || len(resp.Streams) != 1 {
		t.Fatalf("Info = %+v, %v", resp, err)
	}
	if !strings.HasPrefix(resp.Streams[0].URL, livetune.RoutePrefix) || len(tuner.calls) != 1 || len(registrar.calls) != 0 {
		t.Fatalf("stream = %+v, tunes = %d, passthrough calls = %d; want the live tune route only", resp.Streams[0], len(tuner.calls), len(registrar.calls))
	}
}

// An attached node refuses before the tune opens an origin.
func TestInfoAttachedRoleDoesNotTuneLiveSource(t *testing.T) {
	service, scope := newTestService(t, "session-default")
	tuner := &fakeLiveTuner{}
	service.SetLiveTuner(tuner)
	mediaID, scope := liveTestMedia(t, service, scope)
	service.tokens.SetRole(serverrole.Attached)
	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264", "aac"}}})
	if !errors.Is(err, serverrole.ErrAttachedAuthorityRefused) || len(resp.Streams) != 0 || len(tuner.calls) != 0 {
		t.Fatalf("attached live playback = %+v, %v, tunes = %d", resp, err, len(tuner.calls))
	}
}
