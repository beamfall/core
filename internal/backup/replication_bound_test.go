package backup

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

type errReader struct {
	err error
}

func (e errReader) Read([]byte) (int, error) {
	return 0, e.err
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestReadBounded(t *testing.T) {
	const limit int64 = 16
	readErr := errors.New("boom")

	tests := []struct {
		name    string
		r       io.Reader
		want    []byte
		wantErr error
		wantMsg string
	}{
		{
			name: "empty",
			r:    bytes.NewReader(nil),
			want: []byte{},
		},
		{
			name: "under limit",
			r:    bytes.NewReader([]byte("12345678")),
			want: []byte("12345678"),
		},
		{
			name: "exactly limit",
			r:    bytes.NewReader([]byte("0123456789abcdef")),
			want: []byte("0123456789abcdef"),
		},
		{
			name:    "limit plus one",
			r:       bytes.NewReader([]byte("0123456789abcdefX")),
			wantErr: ErrManifestIntegrity,
			wantMsg: "exceeds 16 bytes",
		},
		{
			name:    "well over limit",
			r:       bytes.NewReader(bytes.Repeat([]byte("a"), 64)),
			wantErr: ErrManifestIntegrity,
			wantMsg: "exceeds 16 bytes",
		},
		{
			name:    "reader error",
			r:       errReader{err: readErr},
			wantErr: readErr,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readBounded(tc.r, limit)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("readBounded() error = %v, want errors.Is(_, %v)", err, tc.wantErr)
				}
				if got != nil {
					t.Fatalf("readBounded() returned %d bytes on error, want nil", len(got))
				}
				if tc.wantMsg != "" && !strings.Contains(err.Error(), tc.wantMsg) {
					t.Fatalf("readBounded() error = %q, want substring %q", err.Error(), tc.wantMsg)
				}
				return
			}
			if err != nil {
				t.Fatalf("readBounded() unexpected error = %v", err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("readBounded() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadBoundedReceiptLimit(t *testing.T) {
	r := io.LimitReader(zeroReader{}, maxReplicationReceiptBytes+1)
	got, err := readBounded(r, maxReplicationReceiptBytes)
	if !errors.Is(err, ErrManifestIntegrity) {
		t.Fatalf("readBounded(maxReplicationReceiptBytes+1) error = %v, want errors.Is(_, ErrManifestIntegrity)", err)
	}
	if got != nil {
		t.Fatalf("readBounded(maxReplicationReceiptBytes+1) returned %d bytes, want nil", len(got))
	}
}
