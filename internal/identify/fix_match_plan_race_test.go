package identify_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestPlannedFixMatchRefusesWriterThatRacesPastThePlanCheck (CORE-0707): the
// plan check runs under identify's per-Media write lock, but lock edits,
// ordinal clears and identifications through other paths do not take that
// lock. Each such writer lands after the check returned its state and before
// the commit; the commit's in-transaction compare refuses the apply, writes
// nothing, and leaves the requestID free for a fresh retry.
func TestPlannedFixMatchRefusesWriterThatRacesPastThePlanCheck(t *testing.T) {
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	racers := map[string]func(context.Context, *store.Store) error{
		"field lock edit": func(ctx context.Context, st *store.Store) error {
			_, err := st.SetMediaFieldLock(ctx, "media-alpha", "summary", true, filter)
			return err
		},
		"manual locked field value edit": func(ctx context.Context, st *store.Store) error {
			edited := "Edited Locked Title"
			return st.UpdateMediaMetadata(ctx, "media-alpha", store.MediaMetadata{Title: &edited, Source: store.MutationSourceManual})
		},
		"artwork lock edit": func(ctx context.Context, st *store.Store) error {
			_, err := st.SetMediaFieldLock(ctx, "media-alpha", store.ArtworkLockField("poster"), true, filter)
			return err
		},
		"manual relation lock set": func(ctx context.Context, st *store.Store) error {
			if err := st.UpsertEntity(ctx, store.Entity{ID: "entity-race-rel", LibraryID: "library-local", Kind: "widget", Title: "Race Relation"}); err != nil {
				return err
			}
			_, err := st.SetOperatorMediaRelation(ctx, store.EntityRelation{
				FromEntityID: "entity-race-rel", Name: "member", ToMediaID: "media-alpha",
			}, store.Entity{}, filter, store.ActivityEntry{
				OperationID: "race-rel-op", ProfileID: "profile-default", OccurredAt: time.Now(),
			})
			return err
		},
		"local relation apply": func(ctx context.Context, st *store.Store) error {
			if err := st.UpsertEntity(ctx, store.Entity{ID: "entity-race-local", LibraryID: "library-local", Kind: "widget", Title: "Race Local"}); err != nil {
				return err
			}
			return st.ApplyLocalMetadata(ctx, "media-alpha", store.LocalMetadata{
				Relations:      []store.EntityRelation{{FromEntityID: "entity-race-local", Name: "cast", ToMediaID: "media-alpha"}},
				OwnedRelations: []store.WrittenRelation{{Kind: "widget", Name: "cast"}},
				SignatureField: "sidecar-signature",
				Signature:      "race-sig",
			})
		},
		"operator ordinal clear": func(ctx context.Context, st *store.Store) error {
			_, err := st.ClearMediaOrdinal(ctx, "media-alpha")
			return err
		},
		"identification by another path": func(ctx context.Context, st *store.Store) error {
			title := "Raced Identification"
			_, err := st.CommitMediaIdentification(ctx, "media-alpha", store.IdentificationCommit{
				Metadata:   store.MediaMetadata{Title: &title},
				Provenance: store.MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "cand-race"},
			})
			return err
		},
	}
	for name, race := range racers {
		t.Run(name, func(t *testing.T) {
			st := storetest.Open(t)
			ctx := t.Context()
			ord := store.MediaOrdinal{Sequence: "season", Index: 4}
			title := "Initial Match"
			if _, err := st.CommitMediaIdentification(ctx, "media-alpha", store.IdentificationCommit{
				Metadata:   store.MediaMetadata{Title: &title, OperatorOrdinal: &ord},
				Provenance: store.MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "cand-1"},
			}); err != nil {
				t.Fatalf("seed prior match: %v", err)
			}
			if name == "manual locked field value edit" {
				manualTitle := "Initial Locked Title"
				if err := st.UpdateMediaMetadata(ctx, "media-alpha", store.MediaMetadata{Title: &manualTitle, Source: store.MutationSourceManual}); err != nil {
					t.Fatal(err)
				}
			}
			service := identify.NewService(scraperEngine{}, twoScraperBundles(), st)
			req := identify.FixMatchRequest{
				RequestID: "fix-planned-1", MediaID: "media-alpha", PluginID: "demo", ScraperID: "lookup",
				CandidateID: "cand-2", ClearLocks: []string{}, Filter: filter, PlanToken: "fmp1.test",
			}
			req.CheckPlan = func(ctx context.Context) (string, error) {
				state, err := st.MediaIdentificationState(ctx, "media-alpha", filter)
				if err != nil {
					return "", err
				}
				return state, race(ctx, st)
			}
			if err := service.ApplyFixMatchRequest(ctx, req); !errors.Is(err, store.ErrIdentificationStale) {
				t.Fatalf("raced planned apply err = %v, want ErrIdentificationStale", err)
			}
			before, err := st.MediaIdentificationRevisions(ctx, "media-alpha")
			if err != nil {
				t.Fatal(err)
			}
			for _, revision := range before {
				if revision.RequestID == req.RequestID || revision.CandidateID == "cand-2" {
					t.Fatalf("refused apply committed revision %+v", revision)
				}
			}
			req.CheckPlan = func(ctx context.Context) (string, error) {
				return st.MediaIdentificationState(ctx, "media-alpha", filter)
			}
			if err := service.ApplyFixMatchRequest(ctx, req); err != nil {
				t.Fatalf("replanned apply with the same requestID: %v", err)
			}
			after, err := st.MediaIdentificationRevisions(ctx, "media-alpha")
			if err != nil || len(after) != len(before)+1 || after[len(after)-1].CandidateID != "cand-2" {
				t.Fatalf("revisions after replanned apply = %+v, err=%v", after, err)
			}
			if err := service.ApplyFixMatchRequest(ctx, req); err != nil {
				t.Fatalf("identical replay: %v", err)
			}
			if replayed, err := st.MediaIdentificationRevisions(ctx, "media-alpha"); err != nil || len(replayed) != len(after) {
				t.Fatalf("replay wrote revisions: %+v, err=%v", replayed, err)
			}
		})
	}
}
