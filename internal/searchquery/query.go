package searchquery

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// MaxRunes is the shared work budget for interactive search text. Search is
// type-ahead UI, not a document-ingestion surface; bounding the input keeps FTS
// expression construction, fuzzy ranking, and upstream directory work small.
const MaxRunes = 200

// ErrTooLong is returned before an oversized query reaches a search backend.
var ErrTooLong = errors.New("query must be at most 200 characters")

// Validate accepts Unicode search text within the interactive query budget.
func Validate(query string) error {
	// A valid UTF-8 encoding uses at most four bytes per rune. Rejecting a
	// larger byte string before decoding keeps hostile oversized inputs O(1)
	// here; shorter strings are decoded once and stop as soon as the budget is
	// exceeded instead of being traversed twice by ValidString + RuneCount.
	if len(query) > MaxRunes*utf8.UTFMax {
		return ErrTooLong
	}
	for count := 0; len(query) > 0; count++ {
		if count == MaxRunes {
			return ErrTooLong
		}
		_, size := utf8.DecodeRuneInString(query)
		if size == 1 && query[0] >= utf8.RuneSelf {
			return ErrTooLong
		}
		query = query[size:]
	}
	return nil
}

// Normalize validates the client-supplied text before trimming it. Validating
// first is intentional: otherwise an arbitrarily large whitespace prefix or
// suffix could consume unbounded normalization work and then evade the budget.
func Normalize(query string) (string, error) {
	if err := Validate(query); err != nil {
		return "", err
	}
	return strings.TrimSpace(query), nil
}
