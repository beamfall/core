package store

import (
	"context"
	"testing"
)

// feature:batch-edit — CORE-4155: the plugin's track field and core's operator
// ordinal Index are one value; a manual edit of either lands on both.

func trackTypes(context.Context, LibraryID) (map[string]EntityFieldType, error) {
	return map[string]EntityFieldType{MediaTrackField: EntityFieldText}, nil
}

func TestTrackFieldAndOperatorOrdinalStayInSync(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	m := importBatchMedia(t, st, 2)
	song, plain := m[0].ID, m[1].ID
	if err := st.UpsertMediaFieldsWithSource(ctx, song,
		[]MediaField{{Name: MediaTrackField, Type: EntityFieldText, Text: "03"}}, MutationSourceScan); err != nil {
		t.Fatal(err)
	}
	title := "Song"
	setOrdinal := func(id MediaID, index int) {
		t.Helper()
		err := st.ApplyMediaIdentification(ctx, id, MediaMetadata{Title: &title,
			OperatorOrdinal: &MediaOrdinal{Sequence: "SC8125", Index: index}},
			MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "c"}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	setOrdinal(song, 3)
	setOrdinal(plain, 4)

	trackText := func() string { return fieldByName(t, st, song)[MediaTrackField].Text }
	ordinalIndex := func(id MediaID) int {
		t.Helper()
		o, err := st.MediaOperatorOrdinal(ctx, id)
		if err != nil || o == nil {
			t.Fatalf("MediaOperatorOrdinal(%s) = %v, %v", id, o, err)
		}
		return o.Index
	}

	// Editing the field moves the operator ordinal, keeping its sequence.
	res, err := st.BatchEditApply(ctx, []BatchEditItem{{MediaID: song, Name: MediaTrackField, Value: "07"}}, batchTestFilter, trackTypes)
	if err != nil || !res[0].OK {
		t.Fatalf("apply = %#v, %v", res, err)
	}
	if got := ordinalIndex(song); got != 7 {
		t.Fatalf("ordinal index after field edit = %d, want 7", got)
	}
	if o, _ := st.MediaOperatorOrdinal(ctx, song); o.Sequence != "SC8125" {
		t.Fatalf("sequence = %q, want SC8125", o.Sequence)
	}

	// Editing the ordinal moves the field.
	setOrdinal(song, 9)
	if got := trackText(); got != "09" {
		t.Fatalf("track after ordinal edit = %q, want 09", got)
	}

	// A non-numeric field edit leaves the ordinal alone.
	if _, err := st.BatchEditApply(ctx, []BatchEditItem{{MediaID: song, Name: MediaTrackField, Value: "bonus"}}, batchTestFilter, trackTypes); err != nil {
		t.Fatal(err)
	}
	if got := ordinalIndex(song); got != 9 {
		t.Fatalf("ordinal index after non-numeric edit = %d, want 9", got)
	}

	// Media with no track field (no plugin) gains none from an ordinal edit.
	setOrdinal(plain, 6)
	if _, ok := fieldByName(t, st, plain)[MediaTrackField]; ok {
		t.Fatal("ordinal edit created a track field on Media that has none")
	}
}
