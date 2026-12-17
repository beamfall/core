package nodehostd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
)

const MaxIndexBytes = 32 << 20

// Commit fingerprints the ordered block hashes. The catalog pins this digest,
// so later connections cannot substitute content for a previously issued grant.
func (m *Item) Commit(ctx context.Context, r io.Reader) error {
	if m.Size <= 0 || m.commitmentSize() > MaxIndexBytes {
		return errors.New("invalid origin size")
	}
	m.Blocks = make([]byte, 0, m.commitmentSize())
	block := make([]byte, blockSize)
	for remaining := m.Size; remaining > 0; remaining -= blockSize {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		chunk := block[:min(int64(len(block)), remaining)]
		if _, err := io.ReadFull(r, chunk); err != nil {
			return err
		}
		sum := sha256.Sum256(chunk)
		m.Blocks = append(m.Blocks, sum[:]...)
	}
	m.Digest = m.commitment()
	return nil
}
func (m Item) commitmentSize() int64 { return (1 + (m.Size-1)/blockSize) * sha256.Size }
func (m Item) commitment() string    { sum := sha256.Sum256(m.Blocks); return hex.EncodeToString(sum[:]) }
