package store

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"os"
)

// backupSpool is scratch for backup bytes that are still arriving over the
// network (CORE-0087). It is sealed with AES-256-GCM under a random key that
// lives only in this process's memory, so the bytes never reach disk in the
// clear and writing them takes no library lease: a slow client cannot hold
// the lease that seal and rewrap need. Once the bytes are complete and
// verified they are re-sealed under the library key at disk speed. A crash
// loses the key, which leaves the file as unreadable garbage for the sweeps
// to remove.
type backupSpool struct {
	path string
	key  []byte
	size int64
}

const backupSpoolFrame = 64 << 10

// Each frame is a 4-byte plaintext length, then the sealed plaintext. Data
// frames are never empty and the one empty frame ends the stream. The nonce is
// the frame index and the additional data marks the terminal frame, so a
// reordered, dropped or truncated frame fails authentication.
const (
	backupSpoolFrameData     = 0
	backupSpoolFrameTerminal = 1
)

func backupSpoolAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func backupSpoolNonce(aead cipher.AEAD, index uint64) []byte {
	nonce := make([]byte, aead.NonceSize())
	binary.BigEndian.PutUint64(nonce[len(nonce)-8:], index)
	return nonce
}

// writeBackupSpool seals everything r yields into a new file at path. The
// caller removes the spool when done with it.
func writeBackupSpool(path string, r io.Reader) (*backupSpool, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	aead, err := backupSpoolAEAD(key)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- path is built by the store under its data dir
	if err != nil {
		return nil, err
	}
	spool := &backupSpool{path: path, key: key}
	w := bufio.NewWriterSize(f, backupSpoolFrame+64)
	writeErr := func() error {
		buf := make([]byte, backupSpoolFrame)
		var index uint64
		seal := func(plain []byte, kind byte) error {
			var length [4]byte
			binary.BigEndian.PutUint32(length[:], uint32(len(plain))) // #nosec G115 -- a frame is at most backupSpoolFrame bytes
			if _, err := w.Write(length[:]); err != nil {
				return err
			}
			sealed := aead.Seal(nil, backupSpoolNonce(aead, index), plain, []byte{kind})
			index++
			_, err := w.Write(sealed)
			return err
		}
		for {
			n, err := io.ReadFull(r, buf)
			if n > 0 {
				if sealErr := seal(buf[:n], backupSpoolFrameData); sealErr != nil {
					return sealErr
				}
				spool.size += int64(n)
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return seal(nil, backupSpoolFrameTerminal)
			}
			if err != nil {
				return err
			}
		}
	}()
	if writeErr == nil {
		writeErr = w.Flush()
	}
	if closeErr := f.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		spool.remove()
		return nil, writeErr
	}
	return spool, nil
}

// open streams the spooled plaintext back, authenticating every frame.
func (s *backupSpool) open() (io.ReadCloser, error) {
	aead, err := backupSpoolAEAD(s.key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(s.path)
	if err != nil {
		return nil, err
	}
	return &backupSpoolReader{f: f, r: bufio.NewReaderSize(f, backupSpoolFrame+64), aead: aead}, nil
}

// remove deletes the spool file and forgets its key.
func (s *backupSpool) remove() {
	if s == nil {
		return
	}
	_ = os.Remove(s.path)
	for i := range s.key {
		s.key[i] = 0
	}
}

type backupSpoolReader struct {
	f       *os.File
	r       *bufio.Reader
	aead    cipher.AEAD
	index   uint64
	pending []byte
	done    bool
}

var errBackupSpoolCorrupt = errors.New("backup spool failed authentication")

func (r *backupSpoolReader) Read(p []byte) (int, error) {
	for len(r.pending) == 0 {
		if r.done {
			return 0, io.EOF
		}
		var length [4]byte
		if _, err := io.ReadFull(r.r, length[:]); err != nil {
			return 0, errBackupSpoolCorrupt
		}
		size := int(binary.BigEndian.Uint32(length[:]))
		if size > backupSpoolFrame {
			return 0, errBackupSpoolCorrupt
		}
		sealed := make([]byte, size+r.aead.Overhead())
		if _, err := io.ReadFull(r.r, sealed); err != nil {
			return 0, errBackupSpoolCorrupt
		}
		// Only the terminal frame is empty; its kind is still authenticated.
		kind := byte(backupSpoolFrameData)
		if size == 0 {
			kind = backupSpoolFrameTerminal
		}
		plain, err := r.aead.Open(sealed[:0], backupSpoolNonce(r.aead, r.index), sealed, []byte{kind})
		if err != nil {
			return 0, errBackupSpoolCorrupt
		}
		if kind == backupSpoolFrameTerminal {
			if _, peekErr := r.r.Peek(1); !errors.Is(peekErr, io.EOF) {
				return 0, errBackupSpoolCorrupt
			}
			r.done = true
		}
		r.index++
		r.pending = plain
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (r *backupSpoolReader) Close() error {
	return r.f.Close()
}
