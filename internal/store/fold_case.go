package store

import (
	"database/sql/driver"
	"strings"
	"unicode"

	"modernc.org/sqlite"
)

func init() {
	// SQLite's own lower and NOCASE fold only ASCII.
	sqlite.MustRegisterDeterministicScalarFunction("beamfall_fold_case", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch text := args[0].(type) {
		case string:
			return foldCase(text), nil
		case []byte:
			return foldCase(string(text)), nil
		default:
			return text, nil
		}
	})
}

// foldCase maps text that differs only in letter case to one spelling, by the
// same simple folding as strings.EqualFold. Lower-casing is not enough: Greek
// "Σ" lowers to "σ" but a word ends in "ς". Accents are kept.
func foldCase(text string) string {
	return strings.Map(func(r rune) rune {
		if r < 'A' {
			return r
		}
		least := r
		for other := unicode.SimpleFold(r); other != r; other = unicode.SimpleFold(other) {
			least = min(least, other)
		}
		return least
	}, text)
}
