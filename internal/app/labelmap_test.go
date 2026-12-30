package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/apptest/plugintest"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

func TestApplyLabelMapsPromotesTagsQueuesEntitiesAndRecordsFailures(t *testing.T) {
	t.Parallel()
	st := enrichOpenSeed(t)
	ctx := context.Background()
	filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-local"}}
	bundle := plugin.Bundle{
		ID:          "starlog",
		Version:     "1.0.0",
		DisplayName: plugin.L("Starlog"),
		MediaLabel:  plugin.L("Entry"),
		EntityKinds: []plugin.EntityKind{{
			Name:      "navigator",
			Archetype: "person",
			Relations: []plugin.RelationSpec{{
				Name: "logged-by", ToKind: plugin.MediaKindName,
			}},
		}},
		Layouts: []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		LabelMaps: []plugin.LabelMapSpec{
			{Label: "Space Walk", Tag: "spacewalk", MinConfidence: 0.7},
			{Label: "space walk", Kind: "navigator", Relation: "logged-by", EntityName: "EVA", MinConfidence: 0.7},
		},
	}
	bundle = plugintest.Compatible(bundle)

	got, err := ApplyLabelMaps(ctx, st, bundle, "media-alpha", []plugin.Label{
		{Name: "SPACE   WALK", Confidence: 0.9},
		{Name: "space", Confidence: 0.99},
		{Name: "space walk", Confidence: 0.6},
	}, 0.5, filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tags) != 1 || len(got.Entities) != 1 || got.Unmatched != 2 {
		t.Fatalf("result = %#v, want 1 tag, 1 entity proposal, 2 unmatched", got)
	}
	fields, err := st.MediaFields(ctx, "media-alpha", filter)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := appFieldText(fields, "tag:spacewalk"); !ok || v != "spacewalk" {
		t.Fatalf("tag:spacewalk = %q (ok=%v), want spacewalk", v, ok)
	}
	media, err := st.Media(ctx, "media-alpha", filter)
	if err != nil {
		t.Fatal(err)
	}
	if media.MutatedBy != store.MutationSourceAI {
		t.Fatalf("mutatedBy = %q, want %q", media.MutatedBy, store.MutationSourceAI)
	}
	queue, err := st.PendingAITagQueue(ctx, filter, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(queue) != 1 || queue[0].Tag.TagKind != "entity:navigator:logged-by" || queue[0].Tag.Value != "EVA" || queue[0].Tag.RunID == "" {
		t.Fatalf("pending queue = %#v, want navigator/logged-by EVA", queue)
	}
	statuses, err := st.LibraryIndexStatuses(ctx, filter, labelMapStatusKind(bundle.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 1 || statuses[0].Failures != 1 {
		t.Fatalf("labelmap statuses = %#v, want one visible failure row", statuses)
	}
}

func TestApplyLabelMapsRunRevertTombstonesAutoAcceptedTags(t *testing.T) {
	t.Parallel()
	st := enrichOpenSeed(t)
	ctx := context.Background()
	filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-local"}}
	bundle := plugin.Bundle{
		ID:          "starlog",
		Version:     "1.0.0",
		DisplayName: plugin.L("Starlog"),
		MediaLabel:  plugin.L("Entry"),
		Layouts:     []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		LabelMaps:   []plugin.LabelMapSpec{{Label: "Space Walk", Tag: "spacewalk", MinConfidence: 0.7}},
	}
	bundle = plugintest.Compatible(bundle)

	if _, err := ApplyLabelMaps(ctx, st, bundle, "media-alpha", []plugin.Label{{Name: "space walk", Confidence: 0.9}}, 0.5, filter); err != nil {
		t.Fatal(err)
	}
	pending, err := st.PendingAITags(ctx, "media-alpha", filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].RunID == "" || pending[0].Status != store.PendingAITagApproved {
		t.Fatalf("pending tags = %#v, want one approved tag with run id", pending)
	}
	runID := pending[0].RunID
	if _, err := st.RevertEnrichmentRun(ctx, runID, filter, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	fields, err := st.MediaFields(ctx, "media-alpha", filter)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := appFieldText(fields, "tag:spacewalk"); ok {
		t.Fatalf("tag:spacewalk survived revert: %#v", fields)
	}

	if _, err := ApplyLabelMaps(ctx, st, bundle, "media-alpha", []plugin.Label{{Name: "space walk", Confidence: 0.9}}, 0.5, filter); err != nil {
		t.Fatal(err)
	}
	fields, err = st.MediaFields(ctx, "media-alpha", filter)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := appFieldText(fields, "tag:spacewalk"); ok {
		t.Fatalf("tombstoned tag:spacewalk was reapplied: %#v", fields)
	}
}

func appFieldText(fields []store.MediaField, name string) (string, bool) {
	for _, field := range fields {
		if field.Name == name {
			return field.Text, true
		}
	}
	return "", false
}

type stubLabelRunner struct {
	calls int
	res   integrationhost.MediaLabelResult
	err   error
}

func (r *stubLabelRunner) Run(_ context.Context, _ integrationhost.LocalInferenceRequest) (integrationhost.MediaLabelResult, error) {
	r.calls++
	return r.res, r.err
}

func TestLabelMapHandlerExecutesAndEnforcesGates(t *testing.T) {
	t.Parallel()
	st := enrichOpenSeed(t)
	ctx := t.Context()
	bundle := plugintest.Compatible(plugin.Bundle{
		ID:          "starlog",
		Version:     "1.0.0",
		DisplayName: plugin.L("Starlog"),
		MediaLabel:  plugin.L("Entry"),
		EntityKinds: []plugin.EntityKind{{
			Name:      "navigator",
			Archetype: "person",
			Relations: []plugin.RelationSpec{{
				Name: "logged-by", ToKind: plugin.MediaKindName,
			}},
		}},
		Layouts: []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		LabelMaps: []plugin.LabelMapSpec{
			{Label: "Space Walk", Tag: "spacewalk", MinConfidence: 0.7},
			{Label: "space walk", Kind: "navigator", Relation: "logged-by", EntityName: "EVA", MinConfidence: 0.7},
		},
	})
	registry, err := plugin.NewBuiltinRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}

	runner := &stubLabelRunner{
		res: integrationhost.MediaLabelResult{
			MediaID: "media-alpha",
			Labels:  []integrationhost.LabelConfidence{{Label: "space walk", Confidence: 0.9}},
		},
	}
	handler := LabelMapHandler(st, registry, runner)

	// Happy path promotes matching tag and queues matching entity.
	job, err := NewLabelMapJob(LabelMapJobPayload{
		PluginID:      "starlog",
		MediaID:       "media-alpha",
		InputRoot:     t.TempDir(),
		ModelRoot:     t.TempDir(),
		WorkRoot:      t.TempDir(),
		Binary:        "/bin/true",
		FallbackFloor: 0.5,
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("NewLabelMapJob: %v", err)
	}
	if job.Kind != LabelMapJobKind || job.DedupeKey != "ai.label_map:starlog:media-alpha" {
		t.Fatalf("job = %+v", job)
	}
	if _, err := handler(ctx, job); err != nil {
		t.Fatalf("LabelMapHandler(happy): %v", err)
	}
	if runner.calls != 1 {
		t.Fatalf("runner calls = %d, want 1", runner.calls)
	}
	fields, err := st.MediaFields(ctx, "media-alpha", store.LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := appFieldText(fields, "tag:spacewalk"); !ok || v != "spacewalk" {
		t.Fatalf("tag:spacewalk = %q (ok=%v), want spacewalk", v, ok)
	}
	queue, err := st.PendingAITagQueue(ctx, store.LibraryFilter{AllLibraries: true}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(queue) != 1 || queue[0].Tag.Value != "EVA" {
		t.Fatalf("pending queue = %+v, want EVA", queue)
	}

	// Inactive plugin fails closed before calling inference runner.
	inactiveJob, err := NewLabelMapJob(LabelMapJobPayload{
		PluginID:  "unloaded",
		MediaID:   "media-alpha",
		InputRoot: t.TempDir(),
		ModelRoot: t.TempDir(),
		WorkRoot:  t.TempDir(),
		Binary:    "/bin/true",
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handler(ctx, inactiveJob); err == nil {
		t.Fatal("inactive plugin succeeded")
	}
	if runner.calls != 1 {
		t.Fatalf("runner calls after inactive plugin = %d, want 1", runner.calls)
	}

	// Restricted library media fails closed before calling inference runner.
	restrictedLib, err := st.CreateLibrary(ctx, "Hidden Labelmap", true, "starlog", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	restrictedPath := filepath.Join(t.TempDir(), "hidden.mkv")
	if err := os.WriteFile(restrictedPath, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	rfp, err := store.HashMediaFileContent(restrictedPath)
	if err != nil {
		t.Fatal(err)
	}
	restrictedMedia, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          restrictedLib.ID,
		Path:               restrictedPath,
		Title:              "Restricted Clip",
		Container:          "mkv",
		Codec:              "h264",
		Class:              store.MediaClassVideo,
		ContentFingerprint: rfp,
	})
	if err != nil {
		t.Fatal(err)
	}
	restrictedJob, err := NewLabelMapJob(LabelMapJobPayload{
		PluginID:  "starlog",
		MediaID:   restrictedMedia.ID,
		InputRoot: t.TempDir(),
		ModelRoot: t.TempDir(),
		WorkRoot:  t.TempDir(),
		Binary:    "/bin/true",
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handler(ctx, restrictedJob); err == nil {
		t.Fatal("restricted media succeeded")
	}
	if runner.calls != 1 {
		t.Fatalf("runner calls after restricted media = %d, want 1", runner.calls)
	}
}
