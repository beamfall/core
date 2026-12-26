package photometa

import (
	"encoding/binary"
	"hash/crc32"
	"io"
	"math"
)

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}

// pngChunk builds a complete chunk: length, type, data and CRC.
func pngChunk(typ string, data []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(data))) //nolint:gosec // G115: only small orientation blocks and test chunks are built here.
	b = append(b, typ...)
	b = append(b, data...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[4:]))
}

// pngKept maps the chunks that rendering needs, colour and animation included,
// to the most data each can hold. Any other chunk may carry metadata.
var pngKept = map[string]int64{
	"IHDR": 13, "PLTE": 768, "IDAT": math.MaxInt32, "IEND": 0, "CgBI": 4,
	"tRNS": 256, "cHRM": 32, "gAMA": 4, "iCCP": math.MaxInt32, "sBIT": 4, "sRGB": 1,
	"cICP": 4, "mDCV": 24, "mDCv": 24, "cLLI": 8, "cLLi": 8, "bKGD": 6, "pHYs": 9,
	"acTL": 8, "fcTL": 26, "fdAT": math.MaxInt32,
}

const maxChunks = 1 << 20

// stripPNG keeps only the chunks that rendering needs, re-emitting a
// non-default orientation as a minimal eXIf in place. An unknown critical chunk
// is refused, because a decoder may not skip it.
func stripPNG(src io.ReaderAt, size int64) (*plan, error) {
	p := &plan{}
	p.copyRange(0, int64(len(pngSignature)))
	off := int64(len(pngSignature))
	for range maxChunks {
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
		limit, known := pngKept[typ]
		switch {
		case typ == "eXIf":
			data, err := readAt(src, off+8, n, "png eXIf")
			if err != nil {
				return nil, err
			}
			if o := exifOrientation(data); o != 1 {
				p.literal(pngChunk("eXIf", orientationTIFF(o)))
			}
		case known && n <= limit:
			p.copyRange(off, end-off)
		case known && typ[0]&0x20 == 0:
			return nil, malformed("png %s chunk too long", typ)
		case typ[0]&0x20 == 0:
			return nil, unsupported("png critical chunk %q", typ)
		}
		if typ == "IEND" {
			return p, nil
		}
		off = end
	}
	return nil, malformed("png has too many chunks")
}
