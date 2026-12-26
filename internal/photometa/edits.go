package photometa

import (
	"bytes"
	"cmp"
	"slices"
)

// span is a half-open range [lo,hi) of absolute source offsets.
type span struct{ lo, hi int64 }

// edit replaces [lo,hi) of the source without moving any other byte: with lit,
// which is exactly as long, or with zeros when lit is nil.
type edit struct {
	span
	lit []byte
}

// applyEdits builds a plan copying [0,size) with the edits made in place. They
// may overlap and arrive in any order. Where different edits overlap, the whole
// overlap is zeroed, so an edit can never bring back bytes another one removes.
func applyEdits(size int64, edits []edit) *plan {
	slices.SortFunc(edits, func(a, b edit) int {
		return cmp.Or(cmp.Compare(a.lo, b.lo), cmp.Compare(a.hi, b.hi))
	})
	merged := edits[:0]
	for i := 0; i < len(edits); {
		e := edits[i]
		for i++; i < len(edits) && edits[i].lo < e.hi; i++ {
			if next := edits[i]; next.span != e.span || !bytes.Equal(next.lit, e.lit) {
				e = edit{span: span{e.lo, max(e.hi, next.hi)}}
			}
		}
		if lo, hi := max(e.lo, 0), min(e.hi, size); lo != e.lo || hi != e.hi {
			e = edit{span: span{lo, hi}}
		}
		last := len(merged) - 1
		switch {
		case e.lo >= e.hi:
		case last >= 0 && merged[last].hi == e.lo && merged[last].lit == nil && e.lit == nil:
			merged[last].hi = e.hi
		default:
			merged = append(merged, e)
		}
	}
	p := &plan{pieces: make([]piece, 0, 2*len(merged)+1)}
	pos := int64(0)
	for _, e := range merged {
		p.copyRange(pos, e.lo-pos)
		if e.lit != nil {
			p.literal(e.lit)
		} else {
			p.zeros(e.hi - e.lo)
		}
		pos = e.hi
	}
	p.copyRange(pos, size-pos)
	return p
}

// appendSpan adds s, joining it to the last span if they touch or overlap.
func appendSpan(spans []span, s span) []span {
	if last := len(spans) - 1; last >= 0 && s.lo <= spans[last].hi && s.hi >= spans[last].lo {
		spans[last] = span{min(s.lo, spans[last].lo), max(s.hi, spans[last].hi)}
		return spans
	}
	return append(spans, s)
}

// mergeSpans sorts spans and joins those that touch or overlap.
func mergeSpans(spans []span) []span {
	slices.SortFunc(spans, func(a, b span) int { return cmp.Compare(a.lo, b.lo) })
	out := spans[:0]
	for _, s := range spans {
		if last := len(out) - 1; last >= 0 && s.lo <= out[last].hi {
			out[last].hi = max(out[last].hi, s.hi)
		} else {
			out = append(out, s)
		}
	}
	return out
}

// firstReaching returns the index of the first of the merged spans that ends
// after off.
func firstReaching(spans []span, off int64) int {
	i, _ := slices.BinarySearchFunc(spans, off, func(s span, off int64) int {
		if s.hi <= off {
			return -1
		}
		return 1
	})
	return i
}
