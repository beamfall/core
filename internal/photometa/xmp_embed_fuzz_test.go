package photometa

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"
)

func embedSeeds() [][]byte {
	picture := image.NewGray(image.Rect(0, 0, 4, 4))
	var jpg, pngFile bytes.Buffer
	_ = jpeg.Encode(&jpg, picture, nil)
	_ = png.Encode(&pngFile, picture)
	chunk := func(id string, data []byte) []byte {
		out := append(binary.LittleEndian.AppendUint32([]byte(id), uint32(len(data))), data...) //nolint:gosec // G115: small test fixture.
		return append(out, make([]byte, len(data)%2)...)
	}
	riff := func(chunks ...[]byte) []byte {
		return chunk("RIFF", append([]byte("WEBP"), slices.Concat(chunks...)...))
	}
	frame := chunk("VP8 ", []byte("\x10\x00\x00\x9d\x01\x2a\x04\x00\x04\x00\x00\x00"))
	extended := chunk("VP8X", []byte{4, 0, 0, 0, 3, 0, 0, 3, 0, 0})
	text := append([]byte("iTXtXML:com.adobe.xmp\x00\x00\x00\x00\x00"), "<old/>"...)
	packet := slices.Concat(binary.BigEndian.AppendUint32(nil, uint32(len(text)-4)), text, binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(text))) //nolint:gosec // G115: small test fixture.
	segment := append([]byte{0xFF, 0xE1, 0, 37}, "http://ns.adobe.com/xap/1.0/\x00<old/>"...)
	return [][]byte{
		jpg.Bytes(), slices.Insert(jpg.Bytes(), 2, segment...), append(jpg.Bytes(), "after the end"...),
		pngFile.Bytes(), slices.Insert(pngFile.Bytes(), 33, packet...), slices.Insert(pngFile.Bytes(), 33, slices.Concat(packet, packet)...), append(pngFile.Bytes(), "after the end"...),
		riff(frame), riff(extended, frame, chunk("XMP ", []byte("<old/>"))), riff(extended, frame, chunk("XMP ", []byte("<a/>")), chunk("XMP ", []byte("<b/>"))),
		append(riff(frame), "after the end"...), riff(chunk("XMP ", []byte("<old/>"))), riff(extended), []byte("RIFF\x04\x00\x00\x00WEBP"),
	}
}

// FuzzEmbedXMP: a packet put into any image reads back, and putting the old one
// back gives the old bytes.
func FuzzEmbedXMP(f *testing.F) {
	for _, seed := range embedSeeds() {
		f.Add(seed)
	}
	exif, xmp := jpegSegment(0xE1, "Exif\x00\x00"), jpegSegment(0xE1, jpegXMPPrefix+"<old/>")
	for _, segments := range [][][]byte{{[]byte("MPF"), exif}, {exif, xmp, []byte("MPF")}, {[]byte("MPF"), xmp}} {
		data, _ := mpfJPEG(f, binary.BigEndian, segments...)
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		old, err := XMPPart(data)
		if err != nil {
			return
		}
		packet := []byte("<new>packet</new>")
		out, err := EmbedXMPBytes(bytes.Clone(data), packet)
		if err != nil {
			return
		}
		if got, err := ExtractXMPBytes(out); err != nil || !bytes.Equal(got, packet) {
			t.Fatalf("read back %q, %v from %q", got, err, out)
		}
		undone, err := ReplaceXMPPart(bytes.Clone(out), old)
		if err != nil {
			t.Fatalf("undo: %v\n%q\n%q", err, data, out)
		}
		if len(data) > 20 && len(undone) > 20 && string(data[8:16]) == "WEBPVP8X" {
			data = bytes.Clone(data)
			data[20] = data[20]&^4 | undone[20]&4 // The flag may have said otherwise.
		}
		if !bytes.Equal(undone, data) {
			t.Fatalf("undone\n%q\nwant\n%q", undone, data)
		}
	})
}
