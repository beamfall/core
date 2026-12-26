package photometa

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
)

// eachChunk calls fn with the place of every chunk of samples of t. It returns
// errUnresolved when the track does not say where they all are. The frames of a
// Motion JPEG track are cleaned on the way, and passed one by one; those that do
// not parse are left out, for blankUnused to clear.
func (s *isoScan) eachChunk(t *isoTrack, fn func(span) error) error {
	if t.external || t.stsc == nil || (t.stsz == nil) == (t.stz2 == nil) || (t.stco == nil) == (t.co64 == nil) {
		return errUnresolved
	}
	offsets, err := s.chunkOffsets(t)
	if err != nil {
		return err
	}
	if s.chunks += len(offsets); s.chunks > maxChunkRuns {
		return errUnresolved
	}
	runs, err := s.chunkRuns(*t.stsc)
	if err != nil {
		return err
	}
	sizes, err := s.sampleSizes(t)
	if err != nil {
		return err
	}
	if len(offsets) > 0 && (len(runs) == 0 || runs[0].first != 1) {
		return errUnresolved
	}
	run := 0
	for i, off := range offsets {
		for run+1 < len(runs) && runs[run+1].first <= int64(i)+1 {
			run++
		}
		n := min(runs[run].samples, sizes.left)
		if n == 0 {
			continue
		}
		step := n
		if t.jpeg {
			step = 1
		}
		at := span{off, off}
		for ; n > 0; n -= step {
			size, err := sizes.next(step)
			if err != nil {
				return err
			}
			if at.hi > s.size || size > s.size-at.hi {
				return errUnresolved
			}
			frame := span{at.hi, at.hi + size}
			at.hi = frame.hi
			if !t.jpeg || size == 0 {
				continue
			}
			err = s.jpegs.cleanFrame(frame)
			if err == nil {
				err = fn(frame)
			} else if errors.Is(err, ErrMalformed) {
				s.badFrames, err = true, nil
			}
			if err != nil {
				return err
			}
		}
		if at.lo < at.hi && !t.jpeg {
			if err := fn(at); err != nil {
				return err
			}
		}
	}
	if sizes.left > 0 {
		return errUnresolved
	}
	return nil
}

// table reads the entries of a box that holds a count and a table of them.
func (s *isoScan) table(b box, width int64) ([]byte, error) {
	if b.end-b.body < 8 {
		return nil, errUnresolved
	}
	head, err := readAt(s.src, b.body, 8, "clip "+b.typ)
	if err != nil {
		return nil, err
	}
	count := int64(binary.BigEndian.Uint32(head[4:]))
	if count > maxChunkRuns || count*width > b.end-b.body-8 {
		return nil, errUnresolved
	}
	return readAt(s.src, b.body+8, count*width, "clip "+b.typ)
}

func (s *isoScan) chunkOffsets(t *isoTrack) ([]int64, error) {
	b, width := t.stco, 4
	if b == nil {
		b, width = t.co64, 8
	}
	raw, err := s.table(*b, int64(width))
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(raw)/width)
	for r := (&beReader{b: raw}); len(r.b) > 0; {
		off := r.int63(width)
		if r.err {
			return nil, errUnresolved
		}
		out = append(out, off)
	}
	return out, nil
}

// chunkRun says that the chunks from number first on hold samples each.
type chunkRun struct{ first, samples int64 }

func (s *isoScan) chunkRuns(b box) ([]chunkRun, error) {
	raw, err := s.table(b, 12)
	if err != nil {
		return nil, err
	}
	var out []chunkRun
	for ; len(raw) > 0; raw = raw[12:] {
		run := chunkRun{int64(binary.BigEndian.Uint32(raw)), int64(binary.BigEndian.Uint32(raw[4:]))}
		if len(out) > 0 && run.first <= out[len(out)-1].first {
			return nil, errUnresolved
		}
		out = append(out, run)
	}
	return out, nil
}

// sampleSizes reads the sizes of a track's samples in order.
type sampleSizes struct {
	left  int64
	limit int64 // the file size, which no sum may pass
	fixed int64 // the size of every sample, or 0 to read each from r
	bits  int
	r     *bufio.Reader
	half  int // the second 4-bit size of the last byte read, or -1
	track *isoTrack
}

func (s *isoScan) sampleSizes(t *isoTrack) (*sampleSizes, error) {
	b := t.stsz
	if b == nil {
		b = t.stz2
	}
	if b.end-b.body < 12 {
		return nil, errUnresolved
	}
	head, err := readAt(s.src, b.body, 12, "clip sample sizes")
	if err != nil {
		return nil, err
	}
	out := &sampleSizes{
		left: int64(binary.BigEndian.Uint32(head[8:])), limit: s.size,
		bits: 32, half: -1, track: t,
	}
	if t.stsz != nil {
		out.fixed = int64(binary.BigEndian.Uint32(head[4:]))
	} else if out.bits = int(head[7]); out.bits != 4 && out.bits != 8 && out.bits != 16 {
		return nil, errUnresolved
	}
	if out.fixed > 0 && !t.jpeg {
		return out, nil
	}
	if s.samples += int(out.left); s.samples > maxSamples {
		return nil, errUnresolved
	}
	if out.fixed == 0 && (out.left*int64(out.bits)+7)/8 > b.end-b.body-12 {
		return nil, errUnresolved
	}
	out.r = bufio.NewReader(io.NewSectionReader(s.src, b.body+12, b.end-b.body-12))
	return out, nil
}

// next returns how many bytes the next n samples take up together.
func (z *sampleSizes) next(n int64) (int64, error) {
	z.left -= n
	if z.fixed > 0 {
		return z.fixedSize(n)
	}
	total := int64(0)
	for ; n > 0; n-- {
		size, err := z.one()
		if err != nil {
			return 0, err
		}
		if total += size; total > z.limit {
			return 0, errUnresolved
		}
	}
	return total, nil
}

func (z *sampleSizes) one() (int64, error) {
	if z.half >= 0 {
		size := int64(z.half)
		z.half = -1
		return size, nil
	}
	var raw [4]byte
	field := raw[:max(z.bits/8, 1)]
	if _, err := io.ReadFull(z.r, field); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, errUnresolved
		}
		return 0, err
	}
	switch z.bits {
	case 4:
		z.half = int(field[0] & 0xF)
		return int64(field[0] >> 4), nil
	case 8:
		return int64(field[0]), nil
	case 16:
		return int64(binary.BigEndian.Uint16(field)), nil
	}
	return int64(binary.BigEndian.Uint32(field)), nil
}

// fixedSize is the size of n samples of equal size. For sound the table may
// count uncompressed frames, so the largest of the possible sizes is taken.
func (z *sampleSizes) fixedSize(n int64) (int64, error) {
	t := z.track
	if n > z.limit || z.fixed > z.limit/n || t.frameSize > 1<<16 || t.packetSize > 1<<20 {
		return 0, errUnresolved
	}
	size := z.fixed * n
	if t.handler != "soun" || (z.fixed > 1 && !t.uncompressed) {
		return size, nil
	}
	if !t.uncompressed && t.packetFrames == 0 {
		return 0, errUnresolved
	}
	size = max(size, n*t.frameSize)
	if t.packetFrames > 0 {
		size = max(size, (n+t.packetFrames-1)/t.packetFrames*t.packetSize)
	}
	return size, nil
}
