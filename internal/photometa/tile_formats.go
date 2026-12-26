package photometa

import (
	"bytes"
	"io"
)

// jxlBoxes are the boxes of a JPEG XL file that decoding needs. Among the others
// are Exif, xml and their compressed form, and the original headers of a JPEG.
var jxlBoxes = map[string]bool{"JXL ": true, "ftyp": true, "jxll": true, "jxlc": true, "jxlp": true}

// jxlBoxCost is what each box of a tile takes from the budget of a jpegCleaner.
const jxlBoxCost = 64

const jxlSignature = "\x00\x00\x00\x0CJXL \r\n\x87\n"

// tileFormats are the openings of image files with metadata of their own that a
// strip or tile should not hold: PNG, GIF, RIFF, JPEG 2000, TIFF, BigTIFF, JPEG XR,
// Photoshop, PDF and Matroska. One made of raw samples opens like that once in
// four billion times.
var tileFormats = []string{
	"\x89PNG", "GIF8", "RIFF", "\x00\x00\x00\x0CjP  ", "II*\x00", "MM\x00*", "II+\x00", "MM\x00+", "II\xBC\x01",
	"8BPS", "%PDF", "\x1A\x45\xDF\xA3",
}

func isImageFile(head []byte) bool {
	if len(head) >= 8 && string(head[4:8]) == "ftyp" {
		return true
	}
	for _, opening := range tileFormats {
		if bytes.HasPrefix(head, []byte(opening)) {
			return true
		}
	}
	return false
}

// imageFileTile cleans the strip or tile at, which opens with head and is an image
// file other than a JPEG, or refuses it.
func (w *tiffWalk) imageFileTile(at span, exact bool, head []byte) error {
	isJXL := bytes.HasPrefix(head, []byte(jxlSignature))
	isWebP := len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP"
	if !exact || !isJXL && !isWebP {
		return unsupported("tiff strip or tile is a file of another format")
	}
	if err := w.jpegs.charge(at.hi - at.lo); err != nil {
		return err
	}
	if isJXL {
		return w.jxlTile(at)
	}
	size := at.hi - at.lo
	src := io.NewSectionReader(w.src, at.lo, size)
	p, err := stripWebP(src, size)
	if err != nil {
		return err
	}
	if same, err := p.sameAs(src, size); err != nil || !same {
		return unsupported("tiff WebP strip or tile with metadata")
	}
	return nil
}

func (w *tiffWalk) jxlTile(at span) error {
	parts, err := boxes(w.src, at.lo, at.hi)
	if err == nil {
		err = w.jpegs.charge(jxlBoxCost * int64(len(parts)))
	}
	if err != nil {
		return err
	}
	for _, b := range parts {
		if !jxlBoxes[b.typ] {
			w.edits = append(w.edits, edit{span{b.start + 4, b.start + 8}, freeBoxType})
			w.zero([2]int64{b.body, b.end})
		}
	}
	return nil
}

// sameAs reports whether p leaves every byte of src as it is.
func (p *plan) sameAs(src io.ReaderAt, size int64) (bool, error) {
	at := int64(0)
	for _, pc := range p.pieces {
		switch {
		case pc.zero:
			return false, nil
		case pc.lit != nil:
			was, err := readAt(src, at, min(pc.size, size-at), "webp")
			if err != nil || !bytes.Equal(was, pc.lit) {
				return false, err
			}
		case pc.off != at:
			return false, nil
		}
		at += pc.size
	}
	return at == size, nil
}
