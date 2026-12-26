package photometa

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
)

// A JPEG may hold further images after the first, such as a gain map or a
// preview. An MPF segment lists where they are, counted from its own TIFF
// header, so they need care when a segment before them changes size.

const (
	mpfID = "MPF\x00"
	// mpfEntrySize is the size of a list entry: attributes, the size and the
	// place of the image, and the numbers of two images it depends on.
	mpfEntrySize = 16
	mpfEntryTag  = 0xB002
)

// mpfList is where a segment holds its list of images.
type mpfList struct {
	order binary.ByteOrder
	// base is the TIFF header, and entries the first entry after it.
	base, entries, count int
}

func readMPF(raw []byte) (mpfList, error) {
	list := mpfList{base: bytes.Index(raw, []byte(mpfID)) + len(mpfID)}
	refused := fmt.Errorf("%w: its list of further images is damaged", ErrXMPRefused)
	tiff := raw[list.base:]
	if len(tiff) < 8 {
		return list, refused
	}
	switch string(tiff[:4]) {
	case "II*\x00":
		list.order = binary.LittleEndian
	case "MM\x00*":
		list.order = binary.BigEndian
	default:
		return list, refused
	}
	at := int64(list.order.Uint32(tiff[4:]))
	if at+2 > int64(len(tiff)) {
		return list, refused
	}
	fields := int64(list.order.Uint16(tiff[at:]))
	if at += 2; at+12*fields > int64(len(tiff)) {
		return list, refused
	}
	for ; fields > 0; fields-- {
		if field := tiff[at:]; list.order.Uint16(field) == mpfEntryTag {
			size, start := int64(list.order.Uint32(field[4:])), int64(list.order.Uint32(field[8:]))
			if size%mpfEntrySize != 0 || start+size > int64(len(tiff)) || list.count > 0 {
				return list, refused
			}
			list.entries, list.count = list.base+int(start), int(size/mpfEntrySize)
		}
		at += 12
	}
	return list, nil
}

// jpegImage is a list entry. at is its place in the file, base the TIFF header
// that it counts from, and start the place of the image. main is set for the
// first image, which the list gives no place.
type jpegImage struct {
	at, base, start, size int64
	order                 binary.ByteOrder
	main                  bool
}

// jpegImages returns the entries of all MPF lists of a JPEG, and where the part
// of the file after its segments starts.
func jpegImages(data []byte) (images []jpegImage, rest int64, err error) {
	parts, err := splitJPEG(data)
	if err != nil {
		return nil, 0, err
	}
	off := int64(0)
	for _, part := range parts {
		if part.id == mpfID {
			list, err := readMPF(part.raw)
			if err != nil {
				return nil, 0, err
			}
			for i := range list.count {
				at := list.entries + i*mpfEntrySize
				image := jpegImage{at: off + int64(at), base: off + int64(list.base), order: list.order}
				image.size = int64(list.order.Uint32(part.raw[at+4:]))
				place := int64(list.order.Uint32(part.raw[at+8:]))
				if image.main = place == 0; !image.main {
					image.start = image.base + place
				}
				images = append(images, image)
			}
		}
		if part.kind != partRest {
			off += int64(len(part.raw))
		}
	}
	return images, off, nil
}

// moves reports whether the entry must change with the file: that of the first
// image for its size, and any other when there is an image where it says.
func (image jpegImage) moves(data []byte, rest int64) bool {
	if image.main {
		return image.size > rest && image.size <= int64(len(data))
	}
	return image.start < int64(len(data)) && bytes.HasPrefix(data[image.start:], []byte{0xFF, 0xD8})
}

// moveJPEGImages corrects the lists of images in out, which is data with another
// XMP segment.
func moveJPEGImages(data, out []byte) error {
	if !bytes.HasPrefix(data, []byte{0xFF, 0xD8}) || len(data) == len(out) {
		return nil
	}
	images, rest, err := jpegImages(data)
	if err != nil {
		return err
	}
	moved, _, err := jpegImages(out)
	if err != nil {
		return err
	}
	delta := int64(len(out) - len(data))
	for i, image := range images {
		if !image.moves(data, rest) {
			continue
		}
		value, field := image.size+delta, out[moved[i].at+4:]
		if !image.main {
			value, field = image.start+delta-moved[i].base, field[4:]
			if image.start < rest {
				return fmt.Errorf("%w: its list names an image in front of the first", ErrXMPRefused)
			}
		}
		if value <= 0 || value > math.MaxUint32 {
			return fmt.Errorf("%w: a further image would be out of reach", ErrXMPRefused)
		}
		image.order.PutUint32(field, uint32(value)) //nolint:gosec // G115: checked above.
	}
	return nil
}

// verifyJPEGImages reports whether the lists of out find every image that those
// of data do. The images follow the segments, and are compared with the rest.
func verifyJPEGImages(data, out []byte) error {
	if !bytes.HasPrefix(data, []byte{0xFF, 0xD8}) {
		return nil
	}
	refused := fmt.Errorf("%w: the write would lose a further image", ErrXMPRefused)
	images, rest, err := jpegImages(data)
	if err != nil {
		return err
	}
	moved, newRest, err := jpegImages(out)
	if err != nil || len(images) != len(moved) {
		return refused
	}
	delta := int64(len(out) - len(data))
	for i, was := range images {
		is := moved[i]
		found := is.moves(out, newRest)
		same := was.main == is.main && found
		switch {
		case !was.moves(data, rest):
			// The entry names nothing, so it stays. It must not come to name
			// something by chance, or an undo would change it.
			same = !found && bytes.Equal(data[was.at:was.at+mpfEntrySize], out[is.at:is.at+mpfEntrySize])
		case was.main:
			same = same && is.size == was.size+delta
		default:
			same = same && is.size == was.size && is.start == was.start+delta
		}
		if !same {
			return refused
		}
	}
	return nil
}

// withoutMPFPlaces returns the segment without the size and the place of each
// image, which verifyJPEGImages checks.
func withoutMPFPlaces(raw []byte) []byte {
	raw = bytes.Clone(raw)
	if list, err := readMPF(raw); err == nil {
		for i := range list.count {
			clear(raw[list.entries+i*mpfEntrySize+4:][:8])
		}
	}
	return raw
}
