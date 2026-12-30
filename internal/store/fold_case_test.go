package store

import (
	"strings"
	"testing"
	"unicode"
)

// foldCase gives every case variant of a character one spelling, and never
// joins characters that strings.EqualFold keeps apart.
func TestFoldCaseAgreesWithEqualFold(t *testing.T) {
	t.Parallel()
	for r := rune(1); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		folded := foldCase(string(r))
		if other := foldCase(string(unicode.SimpleFold(r))); folded != other {
			t.Fatalf("foldCase(%q) = %q, its case variant folds to %q", r, folded, other)
		}
		if !strings.EqualFold(folded, string(r)) {
			t.Fatalf("foldCase(%q) = %q, a different character", r, folded)
		}
	}
}
