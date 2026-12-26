package tagwrite

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestUndoOfOldJournals undoes writes that the code before CORE-5042's lossless
// writers made and recorded (commit 43b377d56): data is the file, out what that
// code wrote, and prior its journal.
func TestUndoOfOldJournals(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "old_journals.json"))
	if err != nil {
		t.Fatal(err)
	}
	var journals []struct {
		Name, File string
		Data, Out  []byte
		Updates    map[string][]string
		Prior      *PriorTagSnapshot
	}
	if err := json.Unmarshal(raw, &journals); err != nil {
		t.Fatal(err)
	}
	// The old writer broke these files: it kept bytes that are no frame, and moved
	// data that an iloc atom points to.
	refused := []string{"ID3 junk before the padding", "MP4 offsets of items"}
	for _, j := range journals {
		t.Run(j.Name, func(t *testing.T) {
			restore := map[string][]string{}
			for key := range j.Updates {
				restore[key], _ = lookupTag(j.Prior.Tags, key)
			}
			format := strings.TrimPrefix(filepath.Ext(j.File), ".")
			undone, _, is, err := updateContent(bytes.Clone(j.Out), format, j.File, TagWriteRequest{Tags: restore, Options: WriteOptions{AllowClear: true, Restore: j.Prior.Raw}})
			if errors.Is(err, ErrMutationRefused) && slices.Contains(refused, j.Name) {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, tag := range j.Prior.Raw {
				data := tag.Data
				if tag.Version != 0 {
					data = data[6:] // The size comes between the name and the flags.
				}
				if got, want := bytes.Count(bytes.ToUpper(undone), bytes.ToUpper(data)), bytes.Count(bytes.ToUpper(j.Data), bytes.ToUpper(data)); got != want {
					t.Errorf("%s is there %d times, want %d: %q", tag.Key, got, want, data)
				}
			}
			for key := range restore {
				old, _ := lookupTag(j.Prior.Tags, key)
				if got, _ := lookupTag(is, key); !slices.Equal(got, old) && !j.Prior.HoldsRaw(key) {
					t.Errorf("%s = %q, want %q", key, got, old)
				}
			}
		})
	}
}
