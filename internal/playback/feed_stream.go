package playback

import (
	"context"
	"mime"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

// ReasonFeedStreamUnavailable reports that a catalogued feed entry without a
// playable file could not register its origin stream.
const ReasonFeedStreamUnavailable = "feed-stream-unavailable"

// FeedStream describes the origin enclosure of a catalogued feed entry that
// has no playable file. OriginURL and FeedURL are server-only secrets: neither
// ever reaches a client, a log line or an error string. AuthRef names the
// Subscription's secure-store credential ("" for public feeds).
type FeedStream struct {
	// MediaID names the catalogued Media when it differs from the ID derived
	// from (LibraryID, Key), such as an adopted download whose file went missing.
	MediaID   store.MediaID
	LibraryID store.LibraryID
	// Key is the registration identity, store.SubscriptionEntryStreamKey; the
	// registered Media ID is store.ProvisionalMediaID(LibraryID, Key).
	Key       string
	Title     string
	Container string
	Codec     string
	Class     store.MediaClass
	OriginURL string
	FeedURL   string
	AuthRef   string
}

// FeedStreamRegistrar registers a server-side origin stream for a file-less
// Media and returns that Media's ID; the stream is then served at
// /api/media/proxy/<token> to a TargetMediaProxy Stream Token. It is
// idempotent per Key, and re-registers after a restart empties its registry.
// Interface at the consumer: composition adapts *proxytee.Service.
type FeedStreamRegistrar interface {
	RegisterFeedStream(ctx context.Context, stream FeedStream) (store.MediaID, error)
}

// feedEntryLookup resolves the catalogued feed entry a Media represents.
type feedEntryLookup interface {
	SubscriptionEntryForMedia(ctx context.Context, mediaID store.MediaID) (store.SubscriptionEntry, store.Subscription, bool, error)
}

// PreviewStream is the server-held origin of an entry played from a feed
// preview before the feed is followed (CORE-3672). FeedStream.OriginURL and
// FeedURL are server-only secrets, as for a catalogued entry.
type PreviewStream struct {
	FeedStream
	// EnclosureType seeds container and codec until the file is probed.
	EnclosureType string
}

// FeedPreviewLookup resolves a previewed entry's origin by the Media a preview
// play registered. ok is false when the preview has expired or is unknown.
type FeedPreviewLookup interface {
	PreviewStreamForMedia(ctx context.Context, mediaID store.MediaID) (PreviewStream, bool)
}

// SetFeedPreviews wires the lookup that lets a previewed entry of an unfollowed
// feed play through the proxy. Optional; nil leaves such a Media unavailable.
func (s *Service) SetFeedPreviews(lookup FeedPreviewLookup) {
	s.feedPreviews = lookup
}

// SetFeedStreams wires the origin-stream registrar so a catalogued feed entry
// without a playable file plays through the proxy. Optional; nil (the
// default) leaves such a Media unavailable.
func (s *Service) SetFeedStreams(registrar FeedStreamRegistrar) {
	s.feedStreams = registrar
	if s.feedEntries == nil && s.store != nil {
		s.feedEntries = s.store
	}
}

// playableFiles drops provisional placeholders: their bytes are an in-progress
// proxy copy, which plays only through the proxy stream.
func playableFiles(files []store.MediaFile) []store.MediaFile {
	kept := files[:0:0]
	for _, file := range files {
		if !store.IsProvisionalMediaFile(file) {
			kept = append(kept, file)
		}
	}
	return kept
}

// feedStreamDecision plays a file-less catalogued feed entry through the
// proxy. ok is false when media is not such an entry, so the caller keeps its
// own unavailable verdict.
func (s *Service) feedStreamDecision(ctx context.Context, scope auth.Scope, media store.Media, suffix string, timeline Timeline, profile CapabilityProfile, priority Priority, ov quirkOverlay) (dec decision, ok bool, err error) {
	if s.feedStreams == nil {
		return decision{}, false, nil
	}
	var stream FeedStream
	var enclosureType string
	if s.feedEntries != nil {
		entry, sub, found, lookupErr := s.feedEntries.SubscriptionEntryForMedia(ctx, media.ID)
		if lookupErr == nil && found && entry.EnclosureURL != "" {
			stream = FeedStream{
				MediaID:   media.ID,
				LibraryID: sub.LibraryID,
				Key:       store.SubscriptionEntryStreamKey(sub.ID, entry.GUID),
				OriginURL: entry.EnclosureURL,
				FeedURL:   sub.FeedURL,
				AuthRef:   sub.AuthRef,
			}
			enclosureType = entry.EnclosureType
		}
	}
	if stream.OriginURL == "" && s.feedPreviews != nil {
		if preview, ok := s.feedPreviews.PreviewStreamForMedia(ctx, media.ID); ok && preview.OriginURL != "" {
			stream, enclosureType = preview.FeedStream, preview.EnclosureType
		}
	}
	if stream.OriginURL == "" {
		return decision{}, false, nil
	}
	unavailable := func(reason string) (decision, bool, error) {
		return decision{media: media, verdict: "unavailable", reason: reason, streams: []StreamChoice{}, timeline: timeline}, true, nil
	}
	class := media.Class
	if class == "" {
		class = store.MediaClassAudio
	}
	container, codec := media.Container, media.Codec
	if container == "" || codec == "" {
		container, codec = enclosureFormat(enclosureType)
	}
	stream.Title, stream.Container, stream.Codec, stream.Class = media.Title, container, codec, class
	if !feedEnclosurePlayable(media, enclosureType, profile, ov) {
		return unavailable(ReasonFeedStreamUnavailable)
	}
	registered, regErr := s.feedStreams.RegisterFeedStream(ctx, stream)
	// A registration bound to another Media would front bytes this grant does
	// not name; refuse rather than mint a token for it.
	if regErr != nil || registered != media.ID {
		return unavailable(ReasonFeedStreamUnavailable)
	}
	restricted, err := s.decisionRestricted(ctx, media.LibraryID)
	if err != nil {
		return decision{}, false, err
	}
	expiresAt := s.now().Add(max(time.Hour, 2*time.Duration(media.DurationSeconds)*time.Second)).UTC()
	receiverBound := isReceiverCapabilityProfile(profile)
	token, err := s.issueDecisionGrant(ctx, streamtoken.Grant{
		MediaID:                 media.ID,
		DeviceID:                scope.DeviceID,
		SessionID:               scope.SessionID,
		ProfileID:               scope.ProfileID,
		Restricted:              restricted,
		ProfileCapability:       CapabilityFingerprint(profile),
		ReceiverBound:           receiverBound,
		ReceiverProfileResolved: receiverBound && ov.matched,
		Foreground:              priority == PriorityForeground,
		ExpiresAt:               expiresAt,
		Target:                  streamtoken.TargetMediaProxy,
	})
	if err != nil {
		return decision{}, false, err
	}
	return decision{
		media:   media,
		verdict: "direct-play",
		streams: []StreamChoice{{
			ID:        "direct-" + suffix,
			Kind:      "direct-play",
			URL:       "/api/media/proxy/" + token,
			Token:     token,
			ExpiresAt: expiresAt.Format(time.RFC3339),
		}},
		timeline: timeline,
	}, true, nil
}

// feedEnclosurePlayable judges an un-probed origin enclosure against the
// receiver's capabilities by its declared MIME type. This path serves the
// origin's own bytes, so an enclosure the receiver cannot play as-is is
// unplayable rather than sent raw (an AAC-only receiver offered FLAC). An
// unrecognised MIME type carries no format evidence and stays direct-play.
func feedEnclosurePlayable(media store.Media, enclosureType string, profile CapabilityProfile, ov quirkOverlay) bool {
	container, codec := enclosureFormat(enclosureType)
	if container == "" {
		return true
	}
	judged := media
	judged.Container, judged.Codec, judged.Class = container, codec, store.MediaClassAudio
	if mediaType, _, _ := mime.ParseMediaType(strings.TrimSpace(enclosureType)); strings.HasPrefix(mediaType, "video/") {
		judged.Class = store.MediaClassVideo
	}
	return canDirectPlay(judged, store.MediaFile{}, nil, profile, nil, ov)
}

// EnclosureFormat is enclosureFormat for the composition root's feed preview.
func EnclosureFormat(mimeType string) (container, codec string) { return enclosureFormat(mimeType) }

// enclosureFormat maps an enclosure MIME type to a container and codec; ""
// lets the provisional writer apply its audio default.
func enclosureFormat(mimeType string) (container, codec string) {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(mimeType))
	if err != nil {
		return "", ""
	}
	switch mediaType {
	case "audio/mpeg", "audio/mp3", "audio/mpeg3", "audio/x-mpeg", "audio/x-mp3":
		return "mp3", "mp3"
	case "audio/mp4", "audio/m4a", "audio/x-m4a", "audio/aac", "audio/x-aac", "audio/aacp":
		return "m4a", "aac"
	case "audio/ogg", "audio/vorbis":
		return "ogg", "vorbis"
	case "audio/opus":
		return "ogg", "opus"
	case "audio/flac", "audio/x-flac":
		return "flac", "flac"
	case "video/mp4", "video/x-m4v":
		return "mp4", "h264"
	case "video/quicktime":
		return "mov", "h264"
	}
	return "", ""
}
