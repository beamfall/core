package store

import (
	"errors"
	"testing"
)

func TestIdentificationTagsSkipEncryptedMedia(t *testing.T) {
	ctx := t.Context()
	st, media := seededEncryptedMedia(t, "private-tags")
	defer st.Close()
	title := "private metadata"
	commit := IdentificationCommit{
		Metadata:   MediaMetadata{Title: &title},
		Provenance: MediaMetadataProvenance{PluginID: "fixture", ScraperID: "custom", CandidateID: "candidate"},
		CustomTags: []string{"private-tag-5167"},
	}
	if _, err := st.CommitFixMatch(ctx, media.ID, FixMatchCommit{IdentificationCommit: commit, CustomMetadata: true, Filter: LibraryFilter{AllLibraries: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitMediaIdentification(ctx, media.ID, commit); err != nil {
		t.Fatal(err)
	}
	var leaked int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT count(*) FROM tag WHERE name=?`, commit.CustomTags[0]).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("shared private tags = %d, %v", leaked, err)
	}
	assertNoSharedIdentificationLeak(t, st, media.ID, title)
}

func TestIdentificationTagRollbackAndReplacement(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, media := seededSharedMedia(t)
	defer st.Close()
	title := "first title"
	commit := IdentificationCommit{
		RequestID:  "first",
		Metadata:   MediaMetadata{Title: &title},
		Provenance: MediaMetadataProvenance{PluginID: "fixture", ScraperID: "custom", CandidateID: "candidate"},
		CustomTags: []string{"provider-5167"},
	}
	if _, err := st.CommitMediaIdentification(ctx, media.ID, commit); err != nil {
		t.Fatal(err)
	}
	commit.CustomTags = []string{"replacement-5167"}
	if _, err := st.CommitMediaIdentification(ctx, media.ID, commit); !errors.Is(err, ErrIdentificationRequestConflict) {
		t.Fatalf("reused request: %v", err)
	}
	commit.RequestID = "second"
	commit.ExtraChangeCount = MaxIdentificationChanges
	if _, err := st.CommitMediaIdentification(ctx, media.ID, commit); !errors.Is(err, ErrIdentificationTooManyChanges) {
		t.Fatalf("over-budget commit: %v", err)
	}
	var definitions, links, revisions int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT
        (SELECT count(*) FROM tag WHERE name='replacement-5167'),
        (SELECT count(*) FROM media_tag m JOIN tag t ON t.id=m.tag_id WHERE m.media_id=? AND t.name='provider-5167'),
        (SELECT count(*) FROM media_identification_revision WHERE media_id=?)`, media.ID, media.ID).Scan(&definitions, &links, &revisions); err != nil || definitions != 0 || links != 1 || revisions != 1 {
		t.Fatalf("rollback definitions=%d links=%d revisions=%d error=%v", definitions, links, revisions, err)
	}
	commit.ExtraChangeCount = 0
	commit.CustomTags = nil
	commit.Provenance.PluginID = "builtin"
	if _, err := st.CommitMediaIdentification(ctx, media.ID, commit); err != nil {
		t.Fatal(err)
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT count(*),count(m.media_id) FROM tag t LEFT JOIN media_tag m ON m.tag_id=t.id AND m.media_id=? WHERE t.name='provider-5167'`, media.ID).Scan(&definitions, &links); err != nil || definitions != 1 || links != 0 {
		t.Fatalf("replacement definitions=%d links=%d error=%v", definitions, links, err)
	}
}

func TestIdentificationTagManualOwnership(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"reassign", "bulk", "claim"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			st, media := seededSharedMedia(t)
			defer st.Close()
			filter := LibraryFilter{AllLibraries: true, Revealed: true}
			title := "first"
			commit := IdentificationCommit{
				Metadata:   MediaMetadata{Title: &title},
				Provenance: MediaMetadataProvenance{PluginID: "fixture", ScraperID: "custom", CandidateID: "one"},
				CustomTags: []string{"owned"},
			}
			if _, err := st.CommitMediaIdentification(ctx, media.ID, commit); err != nil {
				t.Fatal(err)
			}
			var tag TagID
			var row int64
			if err := st.catalogR.QueryRowContext(ctx, "SELECT tag_id,rowid FROM media_tag WHERE media_id=?", media.ID).Scan(&tag, &row); err != nil || row >= 0 {
				t.Fatalf("provider row %d: %v", row, err)
			}
			// The next automatic rowid after removing the provider link would reuse its identity.
			if _, err := st.catalogW.ExecContext(ctx, "INSERT INTO tag(id,name,created_at_ms,updated_at_ms) VALUES ('adjacent','adjacent',1,1)"); err != nil {
				t.Fatal(err)
			}
			if _, err := st.catalogW.ExecContext(ctx, "INSERT INTO media_tag(rowid,media_id,tag_id) VALUES (?,?,'adjacent')", row-1, media.ID); err != nil {
				t.Fatal(err)
			}
			if mode != "claim" {
				if _, err := st.UnassignTag(ctx, tag, TagTargetMedia, string(media.ID), filter); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "bulk" {
				if _, err := st.BulkAssignTags(ctx, []TagID{tag}, TagTargetMedia, []string{string(media.ID)}, TagBulkAdd, filter); err != nil {
					t.Fatal(err)
				}
			} else if _, err := st.AssignTag(ctx, tag, TagTargetMedia, string(media.ID), filter); err != nil {
				t.Fatal(err)
			}
			commit.CustomTags = nil
			commit.Provenance.CandidateID = "two"
			if _, err := st.CommitMediaIdentification(ctx, media.ID, commit); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := st.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM media_tag WHERE media_id=? AND tag_id=?", media.ID, tag).Scan(&count); err != nil || count != 1 {
				t.Fatalf("manual assignment lost: count=%d err=%v", count, err)
			}
		})
	}
}
