package main

import (
	"testing"

	filmtv "github.com/beamfall/plugin-filmtv"
	sdk "github.com/beamfall/plugin-sdk"
)

// TestFilmTVScorerReadsAmpersandAsAnd pins the CORE-3866 regression against
// the Film & TV plugin Core ships: a release named with "and" auto-matches the
// provider's "&" title, and the reverse, through the real filename parser and
// scorer. The nine episodes that stayed Unmatched were scored before the
// plugin read "&" as "and"; this keeps the pinned plugin from regressing.
func TestFilmTVScorerReadsAmpersandAsAnd(t *testing.T) {
	parser, scorer := filmtv.New(), filmtv.NewScorer()
	for _, tc := range []struct{ path, candidate string }{
		{"/tv/Carol & The End of The World/Carol.and.The.End.of.the.World.S01E02.1080p.WEB.h264-EDITH.mkv", "Carol & the End of the World"},
		{"/tv/Carol & The End of The World/Carol & The End of The World S01E02.mkv", "Carol and the End of the World"},
	} {
		parsed, ok := parser.Parse(tc.path, sdk.ParseProbe{})
		if !ok || parsed.Class != "episode" {
			t.Fatalf("Parse(%q) = %+v, %t; want an episode", tc.path, parsed, ok)
		}
		got := scorer.Score(sdk.Candidate{Title: tc.candidate, Year: 2023}, parsed)
		if got < filmtv.AutoApplyThreshold {
			t.Errorf("Score(%q vs %q) = %.4f, want at least %.2f", parsed.Title, tc.candidate, got, filmtv.AutoApplyThreshold)
		}
	}
}
