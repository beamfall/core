package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMediaFileMatchesFingerprintVerifiesLegacyHash(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.mkv")
	if err := os.WriteFile(path, []byte("legacy bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	generation := SourceFileGeneration(info)
	legacy, err := HashMediaFileContent(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		generation, fingerprint string
		want                    bool
	}{
		"matching hash":       {generation, legacy, true},
		"other hash":          {generation, HashMediaFilePath("other"), false},
		"replaced generation": {generation + "x", legacy, false},
		"unknown scheme":      {generation, "md5:abc", false},
	} {
		got, err := MediaFileMatchesFingerprint(ctx, path, tc.generation, tc.fingerprint)
		if err != nil || got != tc.want {
			t.Errorf("%s: matched = %v, %v; want %v", name, got, err, tc.want)
		}
	}
}
