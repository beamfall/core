package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Encrypted staging for resumable backup uploads (CORE-0087). Each
// acknowledged chunk is one ciphertext object in
// backups/ingest/sessions/<library>/<id>/, named by its byte range and sealed
// under the library key with a fresh salt and nonce. Its object identity binds
// the session and the range, so a chunk moved or renamed on disk fails
// authentication when the session is read back.

const backupUploadPartSuffix = ".chunk"

type backupUploadPart struct {
	offset int64
	length int64
	path   string
}

func (s *Store) backupUploadStageDir(libraryID LibraryID, id string) string {
	return filepath.Join(s.backupUploadLibraryDir(libraryID), id)
}

func backupUploadPartName(offset, length int64) string {
	return fmt.Sprintf("%020d-%020d%s", offset, length, backupUploadPartSuffix)
}

func backupUploadPartObjectID(id string, offset, length int64) string {
	return fmt.Sprintf("%sbackup-upload/%s/%d-%d", backupStagedObjectPrefix, id, offset, length)
}

func parseBackupUploadPartName(name string) (int64, int64, bool) {
	base, ok := strings.CutSuffix(name, backupUploadPartSuffix)
	if !ok {
		return 0, 0, false
	}
	first, second, ok := strings.Cut(base, "-")
	if !ok || len(first) != 20 || len(second) != 20 {
		return 0, 0, false
	}
	offset, offsetErr := strconv.ParseInt(first, 10, 64)
	length, lengthErr := strconv.ParseInt(second, 10, 64)
	if offsetErr != nil || lengthErr != nil || offset < 0 || length <= 0 {
		return 0, 0, false
	}
	return offset, length, true
}

// listBackupUploadParts returns a session's chunk objects in offset order and
// removes anything else in its directory, such as the temp file of a write
// that was interrupted. The caller holds the session lock.
func listBackupUploadParts(dir string) ([]backupUploadPart, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	parts := make([]backupUploadPart, 0, len(entries))
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		offset, length, ok := parseBackupUploadPartName(entry.Name())
		if !ok || !entry.Type().IsRegular() {
			if err := os.RemoveAll(path); err != nil {
				return nil, err
			}
			continue
		}
		parts = append(parts, backupUploadPart{offset: offset, length: length, path: path})
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].offset < parts[j].offset })
	return parts, nil
}

// writeBackupUploadPart spools one chunk as it streams in and keeps it only
// when it carried exactly its declared bytes and sha256. The network read goes
// to a lease-free spool; only the verified bytes are sealed under the library
// key, so a slow client never holds the library lease.
func writeBackupUploadPart(cipher BackupStagingCipher, libraryID LibraryID, dir, id string, chunk BackupUploadChunk, chunkDigest string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	// The spool's name is not a part name, so listBackupUploadParts removes
	// one an interrupted write left behind.
	hash := sha256.New()
	counter := &byteCounter{}
	src := io.TeeReader(io.LimitReader(chunk.Body, chunk.Length+1), io.MultiWriter(hash, counter))
	spool, err := writeBackupSpool(filepath.Join(dir, ".spool-"+hex.EncodeToString(nonce[:])), src)
	if err != nil {
		return err
	}
	defer spool.remove()
	switch {
	case counter.n != chunk.Length:
		return ValidationError(fmt.Sprintf("chunk carried %d bytes, range declares %d", counter.n, chunk.Length))
	case hex.EncodeToString(hash.Sum(nil)) != chunkDigest:
		return ErrBackupUploadChecksumMismatch
	}
	plain, err := spool.open()
	if err != nil {
		return err
	}
	defer plain.Close()
	path := filepath.Join(dir, backupUploadPartName(chunk.Offset, chunk.Length))
	if err := cipher.EncryptMediaObject(libraryID, plain, path, backupUploadPartObjectID(id, chunk.Offset, chunk.Length)); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// backupUploadPartReader reassembles staged plaintext by decrypting one chunk
// object at a time. Every object authenticates as it is read and must yield
// exactly its range's length, so a truncated, swapped or edited chunk fails
// instead of reaching ingest.
type backupUploadPartReader struct {
	ctx       context.Context
	cipher    BackupStagingCipher
	libraryID LibraryID
	id        string
	parts     []backupUploadPart
	current   io.ReadCloser
	want      int64
	read      int64
}

func newBackupUploadPartReader(ctx context.Context, cipher BackupStagingCipher, libraryID LibraryID, id string, parts []backupUploadPart) *backupUploadPartReader {
	return &backupUploadPartReader{ctx: ctx, cipher: cipher, libraryID: libraryID, id: id, parts: parts}
}

func (r *backupUploadPartReader) Read(p []byte) (int, error) {
	for {
		if r.current == nil {
			if len(r.parts) == 0 {
				return 0, io.EOF
			}
			part := r.parts[0]
			r.parts = r.parts[1:]
			plain, err := r.cipher.OpenMediaObject(r.ctx, r.libraryID, part.path, backupUploadPartObjectID(r.id, part.offset, part.length))
			if err != nil {
				return 0, err
			}
			r.current, r.want, r.read = plain, part.length, 0
		}
		n, err := r.current.Read(p)
		r.read += int64(n)
		if r.read > r.want {
			return 0, errors.New("staged backup chunk is longer than its range")
		}
		if errors.Is(err, io.EOF) {
			closeErr := r.current.Close()
			r.current = nil
			if r.read != r.want {
				return 0, errors.New("staged backup chunk is shorter than its range")
			}
			if closeErr != nil {
				return 0, closeErr
			}
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (r *backupUploadPartReader) Close() error {
	if r.current == nil {
		return nil
	}
	err := r.current.Close()
	r.current = nil
	return err
}

// readBackupUploadRange streams the committed plaintext in [offset, offset+length)
// to dst, decrypting only the chunk objects that overlap it.
func readBackupUploadRange(ctx context.Context, cipher BackupStagingCipher, libraryID LibraryID, id string, parts []backupUploadPart, offset, length int64, dst io.Writer) error {
	end := offset + length
	var covering []backupUploadPart
	for _, part := range parts {
		if part.offset < end && part.offset+part.length > offset {
			covering = append(covering, part)
		}
	}
	if len(covering) == 0 {
		return errors.New("staged backup bytes are missing")
	}
	reader := newBackupUploadPartReader(ctx, cipher, libraryID, id, covering)
	defer reader.Close()
	if skip := offset - covering[0].offset; skip > 0 {
		if _, err := io.CopyN(io.Discard, reader, skip); err != nil {
			return err
		}
	}
	_, err := io.CopyN(dst, reader, length)
	return err
}
