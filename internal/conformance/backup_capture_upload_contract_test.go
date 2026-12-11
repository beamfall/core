package conformance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestBackupCaptureUploadContract(t *testing.T) {
	root := repoRoot(t)
	fixtures := readBackupCaptureJSON(t, filepath.Join(root, "contracts/backup/capture-upload/v1/fixtures.json"))
	if fixtures["contractVersion"] != "1.1.0" {
		t.Fatalf("contractVersion = %v, want 1.1.0", fixtures["contractVersion"])
	}
	pairedMedia := map[string]map[string]string{} // pairingKey -> partRole -> mediaID
	for _, fixture := range fixtures["fixtures"].([]any) {
		f := fixture.(map[string]any)
		endpoint := f["endpoint"].(map[string]any)
		if endpoint["method"] != "POST" || endpoint["path"] != "/v1/backups/media" || endpoint["scope"] != "backup" || endpoint["profileBound"] != true {
			t.Fatalf("%s endpoint drifted: %#v", f["name"], endpoint)
		}
		required := backupCaptureStrings(endpoint["multipartRequired"].([]any))
		if !slices.Contains(required, "libraryID") || !slices.Contains(required, "file") {
			t.Fatalf("%s multipartRequired = %v, want libraryID and file", f["name"], required)
		}
		queue := f["queue"].(map[string]any)
		if queue["backgroundTransfer"] != true || queue["resumable"] != true {
			t.Fatalf("%s lost background/resumable contract: %#v", f["name"], queue)
		}
		deleteGate := queue["deleteAfterBackup"].(map[string]any)
		if deleteGate["requiresConfirmedStorage"] != true {
			t.Fatalf("%s delete gate must require confirmed storage", f["name"])
		}
		if pairing, ok := f["pairing"].(map[string]any); ok {
			key, _ := pairing["pairingKey"].(string)
			role, _ := pairing["partRole"].(string)
			if key == "" || (role != "" && role != "motion") {
				t.Fatalf("%s pairing = %#v, want a key and role '' or motion", f["name"], pairing)
			}
			if pairedMedia[key] == nil {
				pairedMedia[key] = map[string]string{}
			}
			pairedMedia[key][role] = f["serverResult"].(map[string]any)["mediaID"].(string)
		}
	}
	// Both halves of one Live Photo answer with the anchor Media, whichever
	// arrived first (ADR-0045 Amendment A.2.2).
	pairs := 0
	for key, roles := range pairedMedia {
		if still, ok := roles[""]; ok {
			if motion, ok := roles["motion"]; ok {
				pairs++
				if still != motion {
					t.Fatalf("pairing key %s: still Media %s, motion Media %s, want one", key, still, motion)
				}
			}
		}
	}
	if pairs < 2 {
		t.Fatalf("paired fixtures = %d, want still-first and motion-first", pairs)
	}

	openapi := readBackupCaptureJSON(t, filepath.Join(root, "docs/api/openapi.json"))
	upload := openapi["paths"].(map[string]any)["/v1/backups/media"].(map[string]any)["post"].(map[string]any)
	if upload["x-required-scope"] != "backup" {
		t.Fatalf("/v1/backups/media scope = %v, want backup", upload["x-required-scope"])
	}
	form := upload["requestBody"].(map[string]any)["content"].(map[string]any)["multipart/form-data"].(map[string]any)["schema"].(map[string]any)
	required := backupCaptureStrings(form["required"].([]any))
	if !slices.Contains(required, "libraryID") || !slices.Contains(required, "file") {
		t.Fatalf("/v1/backups/media required fields = %v, want libraryID and file", required)
	}
	properties := form["properties"].(map[string]any)
	for _, field := range []string{"pairingKey", "partRole"} {
		if _, ok := properties[field]; !ok {
			t.Fatalf("/v1/backups/media form lacks optional %s", field)
		}
	}
	if slices.Contains(required, "pairingKey") || slices.Contains(required, "partRole") {
		t.Fatalf("/v1/backups/media must keep pairingKey and partRole optional, required = %v", required)
	}
	responses := upload["responses"].(map[string]any)
	for _, status := range []string{"201", "423", "507"} {
		if _, ok := responses[status]; !ok {
			t.Fatalf("/v1/backups/media missing %s response", status)
		}
	}
}

func readBackupCaptureJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- path is a repository testdata or source path built by the test, not external input
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func backupCaptureStrings(values []any) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, value.(string))
	}
	return out
}
