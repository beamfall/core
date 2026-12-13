package playback

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/beamfall/core/internal/store"
)

// mainSuffix names the decision for the item being played, as opposed to the
// declared next item; caption track ids carry it.
const mainSuffix = "main"

// muxedCaptionID is the caption track id of a subtitle stream muxed into the
// file, for the decision named by suffix.
func muxedCaptionID(suffix string, streamIndex int) string {
	return fmt.Sprintf("muxed-%s-%d", suffix, streamIndex)
}

// SidecarKey is the stable identity of a sidecar caption file, derived from its
// recorded relative path. Unlike the sidecar's position in the path-ordered
// list, it does not change when another sidecar (for example a downloaded
// subtitle) is recorded beside it, so a track id or URL an open player holds
// keeps naming the same file. The leading "k" keeps a key from reading as a
// legacy numeric index.
func SidecarKey(relPath string) string {
	sum := sha256.Sum256([]byte(relPath))
	return "k" + hex.EncodeToString(sum[:6])
}

// IsSidecarKey reports whether s has the shape SidecarKey returns.
func IsSidecarKey(s string) bool {
	if len(s) != 13 || s[0] != 'k' {
		return false
	}
	return strings.Trim(s[1:], "0123456789abcdef") == ""
}

// sidecarCaptionID is the caption track id of a sidecar caption file, by its
// stable key.
func sidecarCaptionID(suffix, relPath string) string {
	return fmt.Sprintf("sidecar-%s-%s", suffix, SidecarKey(relPath))
}

// TrackInventory is the stored stream and sidecar inventory ListTracks reads.
type TrackInventory interface {
	MediaFileStreams(ctx context.Context, fingerprint string) ([]store.MediaFileStream, error)
	MediaFileSidecarCaptions(ctx context.Context, mediaID store.MediaID, fingerprint string) ([]store.MediaFileSidecarCaption, error)
	MediaFactsFingerprint(ctx context.Context, id store.MediaID) (fingerprint string, versioned bool, err error)
}

// VersionTracks is one Version of a Media with the audio and caption tracks
// of its primary Part, as listed before playback (CORE-2442). ID is the id
// playbackInfo reports for the Version; caption ids are the ids playbackInfo
// gives the same tracks for the item being played, so a pick made from the
// listing names the same track there. Audio tracks never carry Selected and
// caption tracks never carry a URL: nothing is negotiated or tokenised.
type VersionTracks struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	VideoCodec string `json:"videoCodec,omitempty"`
	HDR        string `json:"hdr,omitempty"`
	// Resolution is the Version's ResolutionLabel, set only for the Version
	// whose frame size the store holds (as VersionInfo.Resolution).
	Resolution    string         `json:"resolution,omitempty"`
	AudioTracks   []AudioTrack   `json:"audioTracks"`
	CaptionTracks []CaptionTrack `json:"captionTracks"`
}

// ListTracks lists a Media's Versions in playback order, files being the
// Media's (VersionLabel, PartOrdinal)-ordered files as the store returns
// them. It reads stored inventory only: no capability negotiation, no stream
// token and no playback session. Every sidecar caption is listed whatever its
// format; the player drops a pick its client cannot draw. media is the Media
// row, whose frame size labels the Version it was probed from.
func ListTracks(ctx context.Context, inv TrackInventory, media store.Media, files []store.MediaFile) ([]VersionTracks, error) {
	mediaID := media.ID
	factsFingerprint, _, err := inv.MediaFactsFingerprint(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	versions := groupVersions(files)
	out := make([]VersionTracks, 0, len(versions))
	for _, version := range versions {
		primary := version[0]
		streams, err := inv.MediaFileStreams(ctx, primary.ContentFingerprint)
		if err != nil {
			return nil, err
		}
		listed := VersionTracks{
			ID:            versionID(mediaID, primary.VersionLabel),
			Label:         primary.VersionLabel,
			AudioTracks:   resolveAudioTrack(streams, nil, nil).tracks,
			CaptionTracks: []CaptionTrack{},
		}
		if primary.ContentFingerprint == factsFingerprint {
			listed.Resolution = ResolutionLabel(media.VideoWidth, media.VideoHeight)
		}
		// The first video stream, as versionInfos reads it for playbackInfo.
		for _, stream := range streams {
			if stream.Type == "video" {
				listed.VideoCodec, listed.HDR = stream.Codec, hdrFormat(stream)
				break
			}
		}
		for i := range listed.AudioTracks {
			listed.AudioTracks[i].Selected = false
		}
		if listed.AudioTracks == nil {
			listed.AudioTracks = []AudioTrack{}
		}
		for _, stream := range streams {
			if stream.Type != "subtitle" {
				continue
			}
			index := stream.Index
			listed.CaptionTracks = append(listed.CaptionTracks, CaptionTrack{
				ID:             muxedCaptionID(mainSuffix, stream.Index),
				Format:         stream.Codec,
				StreamIndex:    &index,
				Language:       stream.Language,
				Forced:         stream.Forced,
				SDH:            stream.HearingImpaired,
				VisualImpaired: stream.VisualImpaired,
				Commentary:     stream.Commentary,
			})
		}
		if primary.ContentFingerprint != "" {
			sidecars, err := inv.MediaFileSidecarCaptions(ctx, mediaID, primary.ContentFingerprint)
			if err != nil {
				return nil, err
			}
			for _, sc := range sidecars {
				if sc.Kind == store.SidecarKindInteractive {
					continue
				}
				listed.CaptionTracks = append(listed.CaptionTracks, CaptionTrack{
					ID:       sidecarCaptionID(mainSuffix, sc.RelPath),
					Format:   sc.Format,
					Language: sc.Language,
					Forced:   sc.Forced,
					SDH:      sc.SDH,
				})
			}
		}
		out = append(out, listed)
	}
	return out, nil
}
