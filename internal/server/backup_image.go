package server

import (
	"bytes"
	"encoding/binary"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"mime"
	"strings"

	"github.com/beamfall/core/internal/store"
)

// backupInspectableImageTypes are the declared image media types that
// inspectBackupImage can validate without transcoding or relabeling.
var backupInspectableImageTypes = map[string]bool{
	"image/jpeg":             true,
	"image/png":              true,
	"image/gif":              true,
	"image/heic":             true,
	"image/heif":             true,
	"image/heic-sequence":    true,
	"image/heif-sequence":    true,
	"image/x-adobe-dng":      true,
	"image/dng":              true,
	"image/x-canon-cr2":      true,
	"image/x-canon-cr3":      true,
	"image/x-nikon-nef":      true,
	"image/x-nikon-nrw":      true,
	"image/x-sony-arw":       true,
	"image/x-olympus-orf":    true,
	"image/x-panasonic-rw2":  true,
	"image/x-pentax-pef":     true,
	"image/x-samsung-srw":    true,
	"image/x-hasselblad-3fr": true,
	"image/tiff":             true,
}

var heifImageBrands = map[string]bool{
	"heic": true,
	"heix": true,
	"heim": true,
	"heis": true,
	"hevc": true,
	"hevx": true,
	"mif1": true,
	"mif2": true,
	"msf1": true,
}

// backupImageTypeInspectable reports whether a declared content type can pass
// the backup image gate. A type that does not parse, or is not an image, is
// left for the store to judge.
func backupImageTypeInspectable(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(contentType))
	if err != nil || !strings.HasPrefix(mediaType, "image/") {
		return true
	}
	return backupInspectableImageTypes[mediaType]
}

// inspectBackupImage applies the hostile-image gate to staged bytes using a
// bounded prefix read.
func inspectBackupImage(staged io.Reader) error {
	prefix, err := readBackupPrefix(staged, maxBackupImageSniffBytes)
	if err != nil {
		return err
	}
	return validateBackupImagePrefix(prefix)
}

func validateBackupImagePrefix(prefix []byte) error {
	if len(prefix) == 0 {
		return store.ValidationError("image decode rejected upload")
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(prefix)); err == nil {
		return validateBackupImageDimensions(int64(cfg.Width), int64(cfg.Height))
	}
	switch {
	case isHEIFImagePrefix(prefix):
		return validateHEIFImagePrefix(prefix)
	case isCR3RawPrefix(prefix):
		return validateCR3RawPrefix(prefix)
	case isTIFFRawPrefix(prefix):
		return validateTIFFRawPrefix(prefix)
	default:
		return store.ValidationError("image decode rejected upload")
	}
}

func validateBackupImageDimensions(width, height int64) error {
	if width <= 0 || height <= 0 || width > maxBackupImagePixels/height {
		return store.ValidationError("image dimensions exceed backup limit")
	}
	return nil
}

type isoBoxSpan struct {
	typ        string
	start, end int
	body       int
}

func parseISOBoxesBounded(data []byte, start, end int, allowTruncatedMdat bool) ([]isoBoxSpan, error) {
	const maxBoxes = 1024
	var out []isoBoxSpan
	off := start
	for off < end {
		if end-off < 8 {
			return nil, store.ValidationError("image decode rejected upload")
		}
		rawSize := binary.BigEndian.Uint32(data[off : off+4])
		typ := string(data[off+4 : off+8])
		hdr := 8
		var size int64
		switch rawSize {
		case 0:
			if allowTruncatedMdat && typ == "mdat" {
				return out, nil
			}
			size = int64(end - off)
		case 1:
			if end-off < 16 {
				return nil, store.ValidationError("image decode rejected upload")
			}
			large := binary.BigEndian.Uint64(data[off+8 : off+16])
			if large < 16 || large > math.MaxInt64 {
				return nil, store.ValidationError("image decode rejected upload")
			}
			size = int64(large)
			hdr = 16
		default:
			if rawSize < 8 {
				return nil, store.ValidationError("image decode rejected upload")
			}
			size = int64(rawSize)
		}
		if size < int64(hdr) {
			return nil, store.ValidationError("image decode rejected upload")
		}
		if size > int64(end-off) {
			if allowTruncatedMdat && typ == "mdat" {
				return out, nil
			}
			return nil, store.ValidationError("image decode rejected upload")
		}
		next := off + int(size)
		out = append(out, isoBoxSpan{typ: typ, start: off, end: next, body: off + hdr})
		off = next
		if len(out) > maxBoxes {
			return nil, store.ValidationError("image decode rejected upload")
		}
	}
	return out, nil
}

func isHEIFImagePrefix(prefix []byte) bool {
	return len(prefix) >= 12 && string(prefix[4:8]) == "ftyp" && heifImageBrands[string(prefix[8:12])]
}

func validateHEIFImagePrefix(prefix []byte) error {
	top, err := parseISOBoxesBounded(prefix, 0, len(prefix), true)
	if err != nil || len(top) == 0 || top[0].typ != "ftyp" {
		return store.ValidationError("image decode rejected upload")
	}
	var meta *isoBoxSpan
	for i := range top {
		if top[i].typ == "meta" {
			meta = &top[i]
			break
		}
	}
	if meta == nil || meta.end-meta.body < 4 {
		return store.ValidationError("image decode rejected upload")
	}
	// meta is a FullBox (4-byte version + flags before child boxes).
	metaChildren, err := parseISOBoxesBounded(prefix, meta.body+4, meta.end, false)
	if err != nil {
		return err
	}
	foundISPE := false
	for _, child := range metaChildren {
		if child.typ == "hdlr" {
			if child.end-child.body < 12 || string(prefix[child.body+8:child.body+12]) != "pict" {
				return store.ValidationError("image decode rejected upload")
			}
		}
		if child.typ != "iprp" {
			continue
		}
		iprpChildren, err := parseISOBoxesBounded(prefix, child.body, child.end, false)
		if err != nil {
			return err
		}
		for _, propContainer := range iprpChildren {
			if propContainer.typ != "ipco" {
				continue
			}
			props, err := parseISOBoxesBounded(prefix, propContainer.body, propContainer.end, false)
			if err != nil {
				return err
			}
			for _, prop := range props {
				if prop.typ != "ispe" {
					continue
				}
				if prop.end-prop.body < 12 {
					return store.ValidationError("image decode rejected upload")
				}
				w := int64(binary.BigEndian.Uint32(prefix[prop.body+4 : prop.body+8]))
				h := int64(binary.BigEndian.Uint32(prefix[prop.body+8 : prop.body+12]))
				if err := validateBackupImageDimensions(w, h); err != nil {
					return err
				}
				foundISPE = true
			}
		}
	}
	if !foundISPE {
		return store.ValidationError("image decode rejected upload")
	}
	return nil
}

func isCR3RawPrefix(prefix []byte) bool {
	return len(prefix) >= 12 && string(prefix[4:8]) == "ftyp" && string(prefix[8:12]) == "crx "
}

func validateCR3RawPrefix(prefix []byte) error {
	top, err := parseISOBoxesBounded(prefix, 0, len(prefix), true)
	if err != nil || len(top) == 0 || top[0].typ != "ftyp" {
		return store.ValidationError("image decode rejected upload")
	}
	for _, b := range top {
		if b.typ == "moov" {
			return nil
		}
	}
	return store.ValidationError("image decode rejected upload")
}

func isTIFFRawPrefix(prefix []byte) bool {
	if len(prefix) < 8 {
		return false
	}
	var bo binary.ByteOrder
	switch string(prefix[0:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return false
	}
	switch bo.Uint16(prefix[2:4]) {
	case 42, 0x4F52, 0x5352, 0x0055:
		return true
	default:
		return false
	}
}

func validateTIFFRawPrefix(prefix []byte) error {
	var bo binary.ByteOrder
	if string(prefix[0:2]) == "II" {
		bo = binary.LittleEndian
	} else {
		bo = binary.BigEndian
	}
	magic := bo.Uint16(prefix[2:4])
	ifd0 := int64(bo.Uint32(prefix[4:8]))
	if ifd0 < 8 || ifd0+2 > int64(len(prefix)) {
		return store.ValidationError("image decode rejected upload")
	}
	const (
		maxIFDs       = 64
		maxIFDEntries = 4096
		tagImageWidth = 0x0100
		tagImageLen   = 0x0101
		tagSubIFDs    = 0x014A
		tagRW2Width   = 0x0007
		tagRW2Height  = 0x0008
	)
	visited := map[int64]bool{}
	queue := []int64{ifd0}
	for len(queue) > 0 && len(visited) < maxIFDs {
		off := queue[0]
		queue = queue[1:]
		if visited[off] {
			return store.ValidationError("image decode rejected upload")
		}
		visited[off] = true
		if off < 8 || off+2 > int64(len(prefix)) {
			return store.ValidationError("image decode rejected upload")
		}
		count := int64(bo.Uint16(prefix[off : off+2]))
		if count <= 0 || count > maxIFDEntries || off+2+12*count+4 > int64(len(prefix)) {
			return store.ValidationError("image decode rejected upload")
		}
		var width, height int64
		var hasWidth, hasHeight bool
		for i := int64(0); i < count; i++ {
			entryOff := off + 2 + 12*i
			tag := bo.Uint16(prefix[entryOff : entryOff+2])
			typ := bo.Uint16(prefix[entryOff+2 : entryOff+4])
			cnt := bo.Uint32(prefix[entryOff+4 : entryOff+8])
			valBytes := prefix[entryOff+8 : entryOff+12]
			switch tag {
			case tagImageWidth, tagRW2Width:
				if magic != 0x0055 && tag == tagRW2Width {
					continue
				}
				if v, ok := tiffScalarInt(bo, typ, cnt, valBytes); ok {
					width, hasWidth = v, true
				}
			case tagImageLen, tagRW2Height:
				if magic != 0x0055 && tag == tagRW2Height {
					continue
				}
				if v, ok := tiffScalarInt(bo, typ, cnt, valBytes); ok {
					height, hasHeight = v, true
				}
			case tagSubIFDs:
				if (typ == 4 || typ == 13) && cnt == 1 {
					subOff := int64(bo.Uint32(valBytes))
					if subOff >= 8 && subOff+2 <= int64(len(prefix)) && !visited[subOff] {
						queue = append(queue, subOff)
					}
				}
			}
		}
		if hasWidth && hasHeight {
			if err := validateBackupImageDimensions(width, height); err != nil {
				return err
			}
		}
		nextIFD := int64(bo.Uint32(prefix[off+2+12*count : off+2+12*count+4]))
		if nextIFD != 0 {
			if visited[nextIFD] {
				return store.ValidationError("image decode rejected upload")
			}
			if nextIFD >= 8 && nextIFD+2 <= int64(len(prefix)) {
				queue = append(queue, nextIFD)
			}
		}
	}
	return nil
}

func tiffScalarInt(bo binary.ByteOrder, typ uint16, count uint32, val []byte) (int64, bool) {
	if count != 1 {
		return 0, false
	}
	switch typ {
	case 3: // SHORT
		return int64(bo.Uint16(val[0:2])), true
	case 4, 13: // LONG, IFD
		return int64(bo.Uint32(val[0:4])), true
	default:
		return 0, false
	}
}
