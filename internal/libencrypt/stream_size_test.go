package libencrypt

import (
	"bytes"
	"testing"
)

func TestStreamSizeMatchesEncryptStream(t *testing.T) {
	for _, n := range []int{0, 1, atRestChunkSize - 1, atRestChunkSize, 2*atRestChunkSize + 1} {
		var out bytes.Buffer
		if err := EncryptStream(&out, bytes.NewReader(make([]byte, n)), make([]byte, 32)); err != nil {
			t.Fatal(err)
		}
		if got := StreamSize(uint64(n)); got != uint64(out.Len()) { //nolint:gosec // non-negative test sizes
			t.Fatalf("StreamSize(%d) = %d, want %d", n, got, out.Len())
		}
		if got := StreamPlaintextSize(uint64(out.Len())); got != uint64(n) { //nolint:gosec // non-negative test sizes
			t.Fatalf("StreamPlaintextSize(%d) = %d, want %d", out.Len(), got, n)
		}
	}
}
