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
		{name: "impossible byte length", query: strings.Repeat("é", MaxRunes*2+1)},
		{name: "invalid utf8", query: string([]byte{0xff})},
		{name: "invalid utf8 after boundary", query: strings.Repeat("a", MaxRunes) + string([]byte{0xff})},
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

func TestNormalizeBoundsRawTextBeforeTrimming(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		query string
		want  string
		ok    bool
	}{
		{name: "trim admitted query", query: "  café\t", want: "café", ok: true},
		{name: "whitespace boundary", query: strings.Repeat(" ", MaxRunes), want: "", ok: true},
		{name: "oversized whitespace", query: strings.Repeat(" ", MaxRunes+1)},
		{name: "oversized whitespace edge", query: strings.Repeat(" ", MaxRunes) + "x"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := Normalize(test.query)
			if test.ok {
				if err != nil || got != test.want {
					t.Fatalf("Normalize = %q, %v; want %q, nil", got, err, test.want)
				}
				return
			}
			if !errors.Is(err, ErrTooLong) {
				t.Fatalf("Normalize error = %v, want ErrTooLong", err)
			}
		})
	}
}
