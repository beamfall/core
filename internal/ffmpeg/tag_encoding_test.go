package ffmpeg

import (
	"bytes"
	"context"
	"maps"
	"os"
	"os/exec"
	"testing"
)

func TestDecodeLegacyText(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"ascii":                {"Udo", "Udo"},
		"valid UTF-8":          {"Jürgens – 演歌", "Jürgens – 演歌"},
		"Latin-1":              {"Udo J\xfcrgens", "Udo Jürgens"},
		"Windows-1252":         {"\x93Caf\xe9\x94 \x80", "“Café” €"},
		"Latin-1 final letter": {"Caf\xe9", "Café"},
		// 0xC9 0xBB is also a valid UTF-8 pair; the string as a whole is not.
		"pair that looks like UTF-8":   {"\xabCAF\xc9\xbb", "«CAFÉ»"},
		"UTF-8 cut inside a character": {"Jürgens J\xc3", "Jürgens J"},
		"undefined Windows-1252 byte":  {"\xfc\x81", "ü\uFFFD"},
		"stored replacement character": {"J\uFFFDrgens", "J\uFFFDrgens"},
	} {
		if got := string(decodeLegacyText([]byte(tc.in))); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestUnmarshalProbeJudgesEachStringAlone(t *testing.T) {
	var got map[string]string
	in := "{\"a\": \"J\xfcr \\\"\x93q\\\\\", \"b\": \"Jür\", \"\xfc\": \"x\"}"
	if err := unmarshalProbe([]byte(in), &got); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"a": "Jür \"“q\\", "b": "Jür", "ü": "x"}; !maps.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	// Truncated output stays an error, never a panic.
	for end := range len(in) {
		if err := unmarshalProbe([]byte(in[:end]), &got); err == nil {
			t.Errorf("decoded JSON cut at %d", end)
		}
	}
}

// TestProbeReadsLegacyTags runs real ffprobe, which itself replaces bytes that
// are not UTF-8 unless told otherwise.
func TestProbeReadsLegacyTags(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	var audio, encodeErr bytes.Buffer
	encode := exec.Command(ffmpegPath, "-v", "error", "-f", "lavfi", "-i", "sine=d=0.5", // #nosec G204 -- test fixture
		"-map_metadata", "-1", "-id3v2_version", "0", "-f", "mp3", "pipe:1")
	encode.Stdout, encode.Stderr = &audio, &encodeErr
	if err := encode.Run(); err != nil {
		t.Fatalf("encode: %v: %s", err, encodeErr.Bytes())
	}
	ctx := context.Background()
	for name, tc := range map[string]struct{ title, artist, wantTitle, wantArtist string }{
		"Latin-1":     {"Aber Bitte Mit Sahne", "Udo J\xfcrgens", "Aber Bitte Mit Sahne", "Udo Jürgens"},
		"valid UTF-8": {"Café", "Udo Jürgens", "Café", "Udo Jürgens"},
		"mixed":       {"\x93Caf\xe9\x94", "Udo Jürgens", "“Café”", "Udo Jürgens"},
	} {
		t.Run(name, func(t *testing.T) {
			tagged, err := os.CreateTemp(t.TempDir(), "tagged-*.mp3")
			if err != nil {
				t.Fatal(err)
			}
			path := tagged.Name()
			_, writeErr := tagged.Write(append(bytes.Clone(audio.Bytes()), id3v1(tc.title, tc.artist)...))
			closeErr := tagged.Close()
			if writeErr != nil {
				t.Fatal(writeErr)
			}
			if closeErr != nil {
				t.Fatal(closeErr)
			}
			check := func(reader string, tags map[string]string, err error) {
				t.Helper()
				if err != nil {
					t.Fatalf("%s: %v", reader, err)
				}
				if tags["title"] != tc.wantTitle || tags["artist"] != tc.wantArtist {
					t.Errorf("%s: title %q artist %q, want %q %q", reader, tags["title"], tags["artist"], tc.wantTitle, tc.wantArtist)
				}
			}
			r := New()
			probe, err := r.Probe(ctx, path)
			check("Probe", probe.Tags, err)
			tags, err := r.ProbeMetadataTags(ctx, path, []string{"title", "artist"})
			check("ProbeMetadataTags", tags, err)
			f, err := os.Open(path) // #nosec G304 -- test fixture
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			origin, err := r.ProbeOrigin(ctx, f, path)
			check("ProbeOrigin", origin.Tags, err)
		})
	}
}

// id3v1 builds the fixed 128-byte trailer; it carries no encoding.
func id3v1(title, artist string) []byte {
	tag := make([]byte, 128)
	copy(tag, "TAG")
	copy(tag[3:33], title)
	copy(tag[33:63], artist)
	return tag
}
