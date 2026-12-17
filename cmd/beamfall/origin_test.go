package main

import (
	"github.com/beamfall/core/internal/ffmpeg"
	"testing"
)

func TestOriginStreamInventory(t *testing.T) {
	tracks := originStreams([]ffmpeg.ProbeStream{
		{Index: 0, Type: "video", Codec: "h264"},
		{Index: 1, Type: "video", Codec: "mjpeg", AttachedPicture: true},
		{Index: 2, Type: "audio", Codec: "ac3", Default: true, Language: "eng", Channels: 6, SampleRate: 48000},
		{Index: 3, Type: "subtitle", Codec: "ass", Forced: true},
	})
	if len(tracks) != 3 || tracks[0].Codec != "h264" || tracks[1].Index != 2 || tracks[1].Codec != "ac3" || tracks[1].Channels != 6 || tracks[1].SampleRate != 48000 || !tracks[1].Default || tracks[1].Language != "eng" || !tracks[2].Forced {
		t.Fatalf("lost stream inventory: %+v", tracks)
	}
}
