package photometa

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
)

func TestEmbedAndExtractXMPJPEG(t *testing.T) {
	// Minimal JPEG with APP0, Exif APP1, SOS, EOI.
	exifBody := append([]byte("Exif\x00\x00"), orientationTIFF(6)...)
	app1Exif := binary.BigEndian.AppendUint16([]byte{0xFF, 0xE1}, uint16(2+len(exifBody))) //nolint:gosec // G115: small test fixture.
	app1Exif = append(app1Exif, exifBody...)
	orig := bytes.Join([][]byte{
		{0xFF, 0xD8},
		{0xFF, 0xE0, 0x00, 0x04, 'J', 'F'},
		app1Exif,
		{0xFF, 0xDA, 0x00, 0x04, 0x00, 0x00, 0x11, 0x22, 0x33},
		{0xFF, 0xD9},
	}, nil)

	xmp1 := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF>v1</rdf:RDF></x:xmpmeta>`)
	withXMP, err := EmbedXMPBytes(orig, xmp1)
	if err != nil {
		t.Fatalf("EmbedXMPBytes: %v", err)
	}
	got, err := ExtractXMPBytes(withXMP)
	if err != nil {
		t.Fatalf("ExtractXMPBytes: %v", err)
	}
	if !bytes.Equal(got, xmp1) {
		t.Fatalf("extracted XMP = %q, want %q", got, xmp1)
	}
	// Exif segment must remain intact.
	if !bytes.Contains(withXMP, exifBody) {
		t.Fatalf("Exif segment was lost during XMP embed")
	}

	// Replace existing XMP with a new packet.
	xmp2 := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF>v2-updated</rdf:RDF></x:xmpmeta>`)
	replaced, err := EmbedXMPBytes(withXMP, xmp2)
	if err != nil {
		t.Fatalf("EmbedXMPBytes replace: %v", err)
	}
	got2, err := ExtractXMPBytes(replaced)
	if err != nil {
		t.Fatalf("ExtractXMPBytes replace: %v", err)
	}
	if !bytes.Equal(got2, xmp2) {
		t.Fatalf("replaced XMP = %q, want %q", got2, xmp2)
	}
	if bytes.Contains(replaced, []byte("v1")) {
		t.Fatalf("old XMP payload still present after replacement")
	}

	// Verify Strip still cleanly strips our embedded XMP.
	v, err := Strip(bytes.NewReader(replaced), int64(len(replaced)))
	if err != nil {
		t.Fatalf("Strip: %v", err)
	}
	stripped, err := io.ReadAll(v)
	if err != nil {
		t.Fatalf("ReadAll stripped: %v", err)
	}
	if bytes.Contains(stripped, []byte("v2-updated")) {
		t.Fatalf("Strip failed to remove embedded XMP")
	}
}

func TestEmbedAndExtractXMPPNG(t *testing.T) {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], 1)
	binary.BigEndian.PutUint32(ihdr[4:8], 1)
	orig := bytes.Join([][]byte{
		pngSignature,
		pngChunk("IHDR", ihdr),
		pngChunk("IDAT", []byte{0x78, 0x9C, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01}),
		pngChunk("IEND", nil),
	}, nil)

	xmp1 := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF>png-v1</rdf:RDF></x:xmpmeta>`)
	withXMP, err := EmbedXMPBytes(orig, xmp1)
	if err != nil {
		t.Fatalf("EmbedXMPBytes PNG: %v", err)
	}
	got, err := ExtractXMPBytes(withXMP)
	if err != nil {
		t.Fatalf("ExtractXMPBytes PNG: %v", err)
	}
	if !bytes.Equal(got, xmp1) {
		t.Fatalf("extracted PNG XMP = %q, want %q", got, xmp1)
	}

	xmp2 := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF>png-v2</rdf:RDF></x:xmpmeta>`)
	replaced, err := EmbedXMPBytes(withXMP, xmp2)
	if err != nil {
		t.Fatalf("EmbedXMPBytes PNG replace: %v", err)
	}
	got2, err := ExtractXMPBytes(replaced)
	if err != nil {
		t.Fatalf("ExtractXMPBytes PNG replace: %v", err)
	}
	if !bytes.Equal(got2, xmp2) {
		t.Fatalf("replaced PNG XMP = %q, want %q", got2, xmp2)
	}
	if bytes.Contains(replaced, []byte("png-v1")) {
		t.Fatalf("old PNG XMP still present")
	}
}

func TestEmbedAndExtractXMPWebP(t *testing.T) {
	// Simple VP8L 10x20 image promoted to VP8X when embedding XMP.
	vp8lPayload := make([]byte, 8)
	vp8lPayload[0] = 0x2F
	bits := uint32(9) | (uint32(19) << 14)
	binary.LittleEndian.PutUint32(vp8lPayload[1:5], bits)
	chunk := append([]byte("VP8L"), binary.LittleEndian.AppendUint32(nil, uint32(len(vp8lPayload)))...) //nolint:gosec // G115: small test fixture.
	chunk = append(chunk, vp8lPayload...)
	riff := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(4+len(chunk)))...) //nolint:gosec // G115: small test fixture.
	orig := append(append(riff, "WEBP"...), chunk...)

	xmp1 := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF>webp-v1</rdf:RDF></x:xmpmeta>`)
	withXMP, err := EmbedXMPBytes(orig, xmp1)
	if err != nil {
		t.Fatalf("EmbedXMPBytes WebP: %v", err)
	}
	got, err := ExtractXMPBytes(withXMP)
	if err != nil {
		t.Fatalf("ExtractXMPBytes WebP: %v", err)
	}
	if !bytes.Equal(got, xmp1) {
		t.Fatalf("extracted WebP XMP = %q, want %q", got, xmp1)
	}
	if string(withXMP[12:16]) != "VP8X" || withXMP[20]&webpFlagXMP == 0 {
		t.Fatalf("expected VP8X with XMP flag set")
	}

	// Replace existing XMP on VP8X.
	xmp2 := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF>webp-v2!</rdf:RDF></x:xmpmeta>`)
	replaced, err := EmbedXMPBytes(withXMP, xmp2)
	if err != nil {
		t.Fatalf("EmbedXMPBytes WebP replace: %v", err)
	}
	got2, err := ExtractXMPBytes(replaced)
	if err != nil {
		t.Fatalf("ExtractXMPBytes WebP replace: %v", err)
	}
	if !bytes.Equal(got2, xmp2) {
		t.Fatalf("replaced WebP XMP = %q, want %q", got2, xmp2)
	}
}
