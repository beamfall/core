package ffmpeg

// strippedStreamTags are the per-stream tags a client-bound output deletes:
// where and when the source was recorded and on what device. FFmpeg's demuxers
// put QuickTime/MP4 track-level udta and mdta keys, Matroska track tags and
// Android capture keys in stream metadata, so a track can carry a position
// even when the container's own tags are dropped.
var strippedStreamTags = []string{
	"location",
	"location-eng",
	"com.apple.quicktime.location.ISO6709",
	"com.apple.quicktime.location.accuracy.horizontal",
	"com.apple.quicktime.location.name",
	"com.apple.quicktime.make",
	"com.apple.quicktime.model",
	"com.apple.quicktime.software",
	"com.apple.quicktime.creationdate",
	"com.android.manufacturer",
	"com.android.model",
	"com.android.version",
	"make",
	"model",
	"creation_time",
	"vendor_id",
}

// clientMetadataStripArgs are the output options every FFmpeg command whose
// bytes reach a client carries (CORE-3805 follow-up): no global metadata and
// no chapters are copied from the source, and the per-stream location, device
// and capture-time tags are deleted. -map_metadata:g leaves FFmpeg's automatic
// per-stream copy on, so language, title and handler_name survive and audio
// and subtitle tracks keep their languages; a bare -map_metadata -1 would
// reset every track to "und". The deletions apply after that copy (an empty
// -metadata value removes the key).
func clientMetadataStripArgs() []string {
	args := make([]string, 0, 4+2*len(strippedStreamTags))
	args = append(args, "-map_metadata:g", "-1", "-map_chapters", "-1")
	for _, tag := range strippedStreamTags {
		args = append(args, "-metadata:s", tag+"=")
	}
	return args
}
