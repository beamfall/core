package scan

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

// Writing tags to one of two equal files parts them: the next scan catalogs the
// one that kept its bytes as an item of its own, whichever comes first.
func TestScanAfterATagWriteCatalogsTheUnchangedCopy(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "store", "testdata", "legacy-tags", "title.m4a"))
	if err != nil {
		t.Fatal(err)
	}
	spec := &sdk.FileManagementSpec{StorageBacked: true, TagWriteback: &sdk.TagWritebackSpec{
		Formats:       []string{"mp4"},
		FieldMappings: []sdk.TagFieldMappingSpec{{Source: "title", FormatKeys: map[string]string{"mp4": "\u00a9nam"}, Writable: true}},
	}}
	for _, names := range [][2]string{{"a.mp4", "b.mp4"}, {"b.mp4", "a.mp4"}} {
		f := newManagedFixture(t)
		written, kept := filepath.Join(f.root, names[0]), filepath.Join(f.root, names[1])
		f.writeBytes(names[0], string(data))
		f.scan()
		f.writeBytes(names[1], string(data))
		f.scan()
		id, all, ctx := f.rowOf(written), store.LibraryFilter{AllLibraries: true}, t.Context()

		if _, err := f.st.SetLibraryFileManagementPolicy(ctx, f.req.LibraryID, store.FileManagementPolicy{TagWritebackMode: store.TagWritebackManualOnly}, all, time.Now()); err != nil {
			t.Fatal(err)
		}
		req := store.FilePlanRequest{LibraryID: f.req.LibraryID, Kind: store.FilePlanWriteTags}
		plan, err := f.st.FilePlanPreview(ctx, req, spec, all)
		if err != nil {
			t.Fatal(err)
		}
		req.ExpectedPlanHash = plan.PlanHash
		batch, _, err := f.st.FilePlanApply(ctx, req, spec, all, time.Now())
		if err != nil || batch.Affected != 1 {
			t.Fatalf("tag write = %+v, %v", batch, err)
		}

		f.scan()
		f.scan()
		if f.rowOf(written) != id {
			t.Errorf("%s left its item", names[0])
		}
		if f.rowOf(kept) == id {
			t.Errorf("%s stands for the bytes of %s", names[1], names[0])
		}
		for _, path := range []string{written, kept} {
			sample, err := store.SampleMediaFileContentChecked(ctx, path, nil)
			if err != nil {
				t.Fatal(err)
			}
			stored, err := f.st.MediaFileFingerprintInLibrary(ctx, f.req.LibraryID, path)
			if err != nil || stored.ContentFingerprint != sample {
				t.Errorf("%s is cataloged as %s, holds %s (%v)", path, stored.ContentFingerprint, sample, err)
			}
		}
	}
}
