package photometa

import (
	"encoding/binary"
	"hash/crc32"
	"io"
)

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}

// pngChunk builds a complete chunk: length, type, data and CRC.
func pngChunk(typ string, data []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(data))) //nolint:gosec // G115: only small orientation blocks and test chunks are built here.
	b = append(b, typ...)
	b = append(b, data...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[4:]))
}

// stripPNG drops eXIf and the text and time chunks, re-emitting a non-default
// orientation as a minimal eXIf in place.
func stripPNG(src io.ReaderAt, size int64) (*plan, error) {
	p := &plan{}
	p.copyRange(0, int64(len(pngSignature)))
	off := int64(len(pngSignature))
	for {
		h, err := readAt(src, off, 8, "png chunk")
		if err != nil {
			return nil, err
		}
		n := int64(binary.BigEndian.Uint32(h[0:4]))
		typ := string(h[4:8])
		end := off + 12 + n
		if n > 1<<31-1 || end > size {
			return nil, malformed("png chunk out of bounds")
		}
		switch typ {
		case "eXIf":
			data, err := readAt(src, off+8, n, "png eXIf")
			if err != nil {
				return nil, err
			}
			if o := exifOrientation(data); o != 1 {
				p.literal(pngChunk("eXIf", orientationTIFF(o)))
			}
		case "tEXt", "zTXt", "iTXt", "tIME":
		default:
			p.copyRange(off, end-off)
		}
		if typ == "IEND" {
			return p, nil
		}
		off = end
	}
}
