package conformance

import (
	"path/filepath"
	"testing"
)

func TestBackupResumableUploadContract(t *testing.T) {
	root := repoRoot(t)
	fixtures := readBackupCaptureJSON(t, filepath.Join(root, "contracts/backup/resumable-upload/v1/fixtures.json"))
	if fixtures["contractVersion"] != "1.0.0" {
		t.Fatalf("contractVersion = %v, want 1.0.0", fixtures["contractVersion"])
	}
	pairedMedia := map[string]map[string]string{}
	sawRejection := false
	for _, raw := range fixtures["fixtures"].([]any) {
		f := raw.(map[string]any)
		create := f["create"].(map[string]any)
		if create["method"] != "POST" || create["path"] != "/v1/backups/{libraryID}/uploads" {
			t.Fatalf("%s create endpoint drifted: %#v", f["name"], create)
		}
		res := f["serverResult"].(map[string]any)
		status := int(res["status"].(float64))
		del := f["deleteAfterBackup"].(map[string]any)
		if del["requiresConfirmedStorage"] != true {
			t.Fatalf("%s deleteAfterBackup must require confirmed storage", f["name"])
		}
		if status >= 400 {
			sawRejection = true
			if res["complete"] != false || del["authorized"] != false {
				t.Fatalf("%s rejection must never complete or authorize phone deletion", f["name"])
			}
			continue
		}
		if fin, ok := f["finalize"].(map[string]any); ok {
			if fin["method"] != "POST" || fin["path"] != "/v1/backups/{libraryID}/uploads/{uploadID}/finalize" {
				t.Fatalf("%s finalize endpoint drifted: %#v", f["name"], fin)
			}
			if key, ok := fin["pairingKey"].(string); ok && key != "" {
				role, _ := fin["partRole"].(string)
				if pairedMedia[key] == nil {
					pairedMedia[key] = map[string]string{}
				}
				pairedMedia[key][role] = res["mediaID"].(string)
			}
		}
	}
	pairs := 0
	for key, roles := range pairedMedia {
		if still, ok := roles[""]; ok {
			if motion, ok := roles["motion"]; ok {
				pairs++
				if still != motion {
					t.Fatalf("pairingKey %s: still=%s motion=%s, want one Media", key, still, motion)
				}
			}
		}
	}
	if pairs < 2 {
		t.Fatalf("paired resumable fixtures = %d, want still-first and motion-first", pairs)
	}
	if !sawRejection {
		t.Fatal("resumable contract fixtures must cover rejection / no-delete cases")
	}
}
