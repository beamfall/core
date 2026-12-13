package graph

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// partEditImport catalogs one single-Part video Media and returns its id and
// Part id (content fingerprint).
func partEditImport(t *testing.T, st *store.Store, path, title string) (store.MediaID, string) {
	t.Helper()
	fp := store.HashMediaFilePath(path)
	media, _, err := st.ImportMediaFile(t.Context(), store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: title, Container: "mkv", Codec: "hevc",
		Class: store.MediaClassVideo, ContentFingerprint: fp,
	})
	if err != nil {
		t.Fatal(err)
	}
	return media.ID, fp
}

func partEditPost(t *testing.T, handler *Handler, query string, vars map[string]any) BatchResultInfo {
	t.Helper()
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		t.Fatal(err)
	}
	resp := graphPost(t, handler, authorizeManager, string(body))
	var decoded struct {
		Data   map[string]BatchResultInfo `json:"data"`
		Errors []graphError               `json:"errors"`
	}
	if err := json.Unmarshal(resp, &decoded); err != nil {
		t.Fatalf("decode: %v (%s)", err, resp)
	}
	if len(decoded.Errors) != 0 {
		t.Fatalf("errors = %#v", decoded.Errors)
	}
	for _, result := range decoded.Data {
		if result.BatchID == "" {
			t.Fatalf("empty batch id in %s", resp)
		}
		return result
	}
	t.Fatalf("no data in %s", resp)
	return BatchResultInfo{}
}

// TestPartEditMutationsOverGraphQL: combineMedia, reorderParts and splitMedia
// run end to end for a manager, each returning an undoable batch.
func TestPartEditMutationsOverGraphQL(t *testing.T) {
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	root := t.TempDir()
	disc1, fp1 := partEditImport(t, st, filepath.Join(root, "Alpha.Film.mkv"), "Alpha Film")
	disc2, fp2 := partEditImport(t, st, filepath.Join(root, "Beta.Film.mkv"), "Beta Film")

	partEditPost(t, handler,
		`mutation($targetMediaID:String!,$sourceMediaIDs:[String!]!){ combineMedia(targetMediaID:$targetMediaID, sourceMediaIDs:$sourceMediaIDs){ batchID affected } }`,
		map[string]any{"targetMediaID": disc1, "sourceMediaIDs": []string{string(disc2)}})
	assertPartOrder(t, st, disc1, fp1, fp2)

	reorder := partEditPost(t, handler,
		`mutation($mediaID:String!,$partIDs:[String!]!){ reorderParts(mediaID:$mediaID, partIDs:$partIDs){ batchID affected } }`,
		map[string]any{"mediaID": disc1, "partIDs": []string{fp2, fp1}})
	assertPartOrder(t, st, disc1, fp2, fp1)
	partEditPost(t, handler,
		`mutation($batchID:String!){ undoBatch(batchID:$batchID){ batchID affected } }`,
		map[string]any{"batchID": reorder.BatchID})
	assertPartOrder(t, st, disc1, fp1, fp2)

	partEditPost(t, handler,
		`mutation($mediaID:String!,$partIDs:[String!]!){ splitMedia(mediaID:$mediaID, partIDs:$partIDs){ batchID affected } }`,
		map[string]any{"mediaID": disc1, "partIDs": []string{fp2}})
	assertPartOrder(t, st, disc1, fp1)
	assertPartOrder(t, st, disc2, fp2)
}

// TestPartEditMutationsRequireManagerRole: a viewer cannot edit Parts.
func TestPartEditMutationsRequireManagerRole(t *testing.T) {
	handler := newTestHandler(t)
	resp := graphPost(t, handler, authorizeViewer,
		`{"query":"mutation{ reorderParts(mediaID:\"media-alpha\", partIDs:[\"x\"]){ batchID } }"}`)
	var decoded response
	if err := json.Unmarshal(resp, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded.Errors) != 1 || decoded.Errors[0].Message != "manager role required" {
		t.Fatalf("errors = %#v, want manager role required", decoded.Errors)
	}
}

func assertPartOrder(t *testing.T, st *store.Store, mediaID store.MediaID, want ...string) {
	t.Helper()
	files, err := st.MediaFilesForMedia(t.Context(), mediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(want))
	if len(files) != len(want) {
		t.Fatalf("%s has %d Parts, want %d", mediaID, len(files), len(want))
	}
	for _, f := range files {
		if f.PartOrdinal < 0 || f.PartOrdinal >= len(got) {
			t.Fatalf("%s Part ordinal %d out of range", mediaID, f.PartOrdinal)
		}
		got[f.PartOrdinal] = f.ContentFingerprint
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s Parts = %v, want %v", mediaID, got, want)
		}
	}
}

// TestUnpairMotionPartOverGraphQL: a scan-paired still and clip come apart
// through unpairMotionPart, and undoBatch pairs them again (CORE-2987).
func TestUnpairMotionPartOverGraphQL(t *testing.T) {
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	root := t.TempDir()
	importFile := func(name string, class store.MediaClass, container string, seconds int) (store.MediaID, string) {
		t.Helper()
		path := filepath.Join(root, name)
		fp := store.HashMediaFilePath(path)
		media, _, err := st.ImportMediaFile(t.Context(), store.ImportMediaFile{
			LibraryID: "library-local", Path: path, Title: "IMG_7", Container: container, Codec: "hevc",
			Class: class, ContentFingerprint: fp, DurationSecondsHint: seconds,
		})
		if err != nil {
			t.Fatal(err)
		}
		return media.ID, fp
	}
	still, stillFP := importFile("IMG_7.HEIC", store.MediaClassImage, "heic", 0)
	clip, clipFP := importFile("IMG_7.MOV", store.MediaClassVideo, "mov", 3)
	if paired, err := st.PairMotionParts(t.Context(), "library-local", time.Now()); err != nil || len(paired) != 1 {
		t.Fatalf("paired = %+v, err %v", paired, err)
	}
	assertPartOrder(t, st, still, stillFP, clipFP)

	unpair := partEditPost(t, handler,
		`mutation($mediaID:String!){ unpairMotionPart(mediaID:$mediaID){ batchID affected } }`,
		map[string]any{"mediaID": still})
	assertPartOrder(t, st, still, stillFP)
	assertPartOrder(t, st, clip, clipFP)

	partEditPost(t, handler,
		`mutation($batchID:String!){ undoBatch(batchID:$batchID){ batchID affected } }`,
		map[string]any{"batchID": unpair.BatchID})
	assertPartOrder(t, st, still, stillFP, clipFP)
}
