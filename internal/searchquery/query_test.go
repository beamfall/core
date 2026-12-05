package searchquery

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateCountsRunesAndRejectsInvalidUTF8(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		query string
		ok    bool
	}{
		{name: "empty", ok: true},
		{name: "ascii boundary", query: strings.Repeat("a", MaxRunes), ok: true},
		{name: "unicode boundary", query: strings.Repeat("é", MaxRunes), ok: true},
		{name: "ascii over", query: strings.Repeat("a", MaxRunes+1)},
		{name: "unicode over", query: strings.Repeat("é", MaxRunes+1)},
		{name: "invalid utf8", query: string([]byte{0xff})},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := Validate(test.query)
			if test.ok && err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if !test.ok && !errors.Is(err, ErrTooLong) {
				t.Fatalf("Validate error = %v, want ErrTooLong", err)
			}
		})
	}
}
