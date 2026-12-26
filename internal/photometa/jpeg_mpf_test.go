package photometa

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"slices"
	"strings"
	"testing"
)

// mpfSegment lists a first image of the given size and a second one, whose place
// counts from the TIFF header in the segment.
func mpfSegment(order binary.ByteOrder, first, second, place uint32) []byte {
	body := []byte(mpfID + "II*\x00\x08\x00\x00\x00")
	if order == binary.ByteOrder(binary.BigEndian) {
		body = []byte(mpfID + "MM\x00*\x00\x00\x00\x08")
	}
	u32 := func(vals ...uint32) {
		for _, v := range vals {
			field := make([]byte, 4)
			order.PutUint32(field, v)
			body = append(body, field...)
		}
	}
	u16 := func(vals ...uint16) {
		for _, v := range vals {
			field := make([]byte, 2)
			order.PutUint16(field, v)
			body = append(body, field...)
		}
	}
	u16(2, 0xB001, 4)
	u32(1, 2)
	u16(mpfEntryTag, 7)
	u32(32, 38, 0) // The entries follow the two fields.
	u32(0x20030000, first, 0, 0, 0, second, place, 0)
	return jpegSegment(0xE2, string(body))
}

// mpfJPEG returns a JPEG with these segments in front of its picture and a
// second image after it. The segment named MPF is a list of the two.
func mpfJPEG(t testing.TB, order binary.ByteOrder, segments ...[]byte) (data, second []byte) {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	picture := buf.Bytes()[2:]
	second = bytes.Clone(buf.Bytes())
	build := func(list []byte) (head []byte, base int) {
		head = []byte{0xFF, 0xD8}
		for _, segment := range segments {
			if string(segment) == "MPF" {
				segment, base = list, len(head)+4+len(mpfID)
			}
			head = append(head, segment...)
		}
		return head, base
	}
	head, base := build(mpfSegment(order, 0, 0, 0))
	first := len(head) + len(picture)
	head, _ = build(mpfSegment(order, uint32(first), uint32(len(second)), uint32(first-base))) //nolint:gosec // G115: small test fixture.
	return slices.Concat(head, picture, second), second
}

func TestXMPKeepsFurtherJPEGImages(t *testing.T) {
	exif := jpegSegment(0xE1, "Exif\x00\x00II*\x00\x08\x00\x00\x00\x00\x00\x00\x00\x00\x00")
	icc := jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x01profile")
	xmp := jpegSegment(0xE1, jpegXMPPrefix+"<old/>")
	list := []byte("MPF")
	for name, segments := range map[string][][]byte{
		"list last, no XMP":     {exif, icc, list},
		"list first, no XMP":    {list, exif, icc},
		"list only":             {list},
		"XMP in front of list":  {exif, xmp, icc, list},
		"XMP after list":        {exif, list, icc, xmp},
		"list in front of Exif": {list, icc, exif, xmp},
	} {
		for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			data, second := mpfJPEG(t, order, segments...)
			part, err := XMPPart(data)
			if err != nil {
				t.Fatal(err)
			}
			for _, packet := range []string{"<a packet that is longer/>", "<x/>", ""} {
				out, err := EmbedXMPBytes(data, []byte(packet))
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				images, _, err := jpegImages(out)
				if err != nil || len(images) != 2 {
					t.Fatalf("%s: %d images, %v", name, len(images), err)
				}
				if first := len(out) - len(second); images[0].size != int64(first) || images[1].start != int64(first) || !bytes.Equal(out[images[1].start:], second) {
					t.Errorf("%s, packet %q: the list says %+v, the second image is at %d", name, packet, images, first)
				}
				undone, err := ReplaceXMPPart(out, part)
				if packet == "" && part != nil {
					continue // Nothing says where the removed segment was.
				}
				if err != nil || !bytes.Equal(undone, data) {
					t.Errorf("%s, packet %q: undo gave other bytes, %v", name, packet, err)
				}
			}
		}
	}
}

func TestDamagedJPEGImageList(t *testing.T) {
	data, _ := mpfJPEG(t, binary.LittleEndian, []byte("MPF"))
	// An entry that points to no image has nothing to follow.
	at := bytes.Index(data, []byte(mpfID)) + len(mpfID) + 38 + 16 + 8
	stale := bytes.Clone(data)
	stale[at] ^= 1
	if out, err := EmbedXMPBytes(stale, []byte("<x/>")); err != nil || !bytes.Contains(out, stale[at-8:at+4]) {
		t.Errorf("a stale entry changed: %v", err)
	}
	broken := bytes.Replace(data, []byte("II*\x00\x08"), []byte("II*\x00\xF8"), 1)
	if _, err := EmbedXMPBytes(broken, []byte("<x/>")); !errors.Is(err, ErrXMPRefused) {
		t.Errorf("a list that cannot be read gave %v", err)
	}
	out, err := EmbedXMPBytes(data, []byte(strings.Repeat("x", 300)))
	if err != nil {
		t.Fatal(err)
	}
	images, _, _ := jpegImages(out)
	binary.LittleEndian.PutUint32(out[images[1].at+8:], uint32(images[1].start-images[1].base-1)) //nolint:gosec // G115: small test fixture.
	if err := verifyJPEGImages(data, out); !errors.Is(err, ErrXMPRefused) {
		t.Errorf("a lost image gave %v", err)
	}
}
