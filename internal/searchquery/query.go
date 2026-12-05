package searchquery

import (
	"errors"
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
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) > MaxRunes {
		return ErrTooLong
	}
	return nil
}
