package playback

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

// joinFragments writes the fMP4 media segments parts, in order, to dst as one
// media segment (CORE-1843). The first part's styp box opens it and every part
// contributes its fragments (moof and mdat, whose sample offsets are relative
// to their own moof, so they move unchanged). sidx boxes are dropped: each
// indexes only the part it came from. The caller supplies a private staging file.
func joinFragments(dst *os.File, open func(string) (*os.File, error), parts []string) error {
	for i, part := range parts {
		f, err := open(part)
		if err != nil {
			return err
		}
		err = writeJoinedPart(dst, f, i == 0, i == len(parts)-1)
		_ = f.Close()
		if err != nil {
			return fmt.Errorf("join segment %s: %w", filepath.Base(part), err)
		}
	}
	return nil
}

func writeJoinedPart(dst, src *os.File, first, last bool) error {
	info, err := src.Stat()
	if err != nil {
		return err
	}
	var box mediaBoxHeader
	end := info.Size()
	for off := int64(0); off < end; off += box.size {
		if err := box.read(src, off, end-off); err != nil {
			return err
		}
		kind := string(box.bytes[4:8])
		if kind == "sidx" || (kind == "styp" && !first) {
			continue
		}
		start, size := off, box.size
		if box.toEOF && !last {
			// In the joined file this box ends before the next Part. Replace
			// size 0 with the actual size without shifting its payload offsets.
			if size > math.MaxUint32 {
				return errors.New("end-of-part box is too large for its original header")
			}
			binary.BigEndian.PutUint32(box.bytes[:4], uint32(size)) // #nosec G115 -- box.size is within [8, MaxUint32].
			if _, err := dst.Write(box.bytes[:box.headerSize]); err != nil {
				return err
			}
			start += box.headerSize
			size -= box.headerSize
		}
		if _, err := src.Seek(start, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyN(dst, src, size); err != nil {
			return err
		}
	}
	return nil
}

// joinArtifact serializes writers by destination and publishes from a private
// staging file only while the same session still owns the directory.
func (s *Sessions) joinArtifact(ctx context.Context, h *hlsSession, dst string, parts []string, version uint64) error {
	for {
		s.mu.Lock()
		if h.state != sessionRunning {
			s.mu.Unlock()
			return ErrSessionEvicted
		}
		if h.artifactVersion != version {
			s.mu.Unlock()
			return ErrArtifactChanged
		}
		if wait := h.joins[dst]; wait != nil {
			s.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return ctx.Err()
			case <-h.scratch.cutoff:
				return ErrSessionEvicted
			}
		}
		if h.joins == nil {
			h.joins = make(map[string]chan struct{})
		}
		done := make(chan struct{})
		h.joins[dst] = done
		// A same-directory start must wait until the join has published or
		// discarded its staging file. The inputs are already finalized.
		s.holdInspectionLocked(h)
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(h.joins, dst)
			close(done)
			s.releaseInspectionLocked(h)
			s.mu.Unlock()
		}()
		break
	}
	if h.artifactReady(dst) {
		return nil
	}
	rel, err := h.artifactRelativePath(dst)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(h.dir, ".join-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	join := joinFragments
	if s.join != nil {
		join = s.join
	}
	err = join(tmp, func(path string) (*os.File, error) {
		f, _, err := h.openArtifact(path)
		return f, err
	}, parts)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	s.mu.Lock()
	live := h.state == sessionRunning
	s.mu.Unlock()
	if !live {
		return ErrSessionEvicted
	}
	err = os.Rename(tmp.Name(), filepath.Join(h.dir, rel))
	s.mu.Lock()
	live = h.state == sessionRunning
	s.mu.Unlock()
	if !live {
		return ErrSessionEvicted
	}
	return err
}

// mediaBoxHeader holds the decoded boundaries and original bytes of one ISO-BMFF box.
type mediaBoxHeader struct {
	bytes      [16]byte
	size       int64
	headerSize int64
	toEOF      bool
}

func (h *mediaBoxHeader) read(src io.ReaderAt, off, remaining int64) error {
	if remaining < 8 {
		return errors.New("trailing bytes are not a box")
	}
	if _, err := src.ReadAt(h.bytes[:8], off); err != nil {
		return err
	}
	h.size = int64(binary.BigEndian.Uint32(h.bytes[:4]))
	h.headerSize = 8
	h.toEOF = h.size == 0
	switch h.size {
	case 0:
		h.size = remaining
	case 1:
		if remaining < 16 {
			return errors.New("truncated box header")
		}
		if _, err := src.ReadAt(h.bytes[8:16], off+8); err != nil {
			return err
		}
		large := binary.BigEndian.Uint64(h.bytes[8:16])
		if large > uint64(remaining) { // #nosec G115 -- remaining >= 16.
			return fmt.Errorf("box %q has size %d with %d bytes left", h.bytes[4:8], large, remaining)
		}
		h.size = int64(large) // #nosec G115 -- large <= remaining, an int64.
		h.headerSize = 16
	}
	if h.size < h.headerSize || h.size > remaining {
		return fmt.Errorf("box %q has size %d with %d bytes left", h.bytes[4:8], h.size, remaining)
	}
	return nil
}
