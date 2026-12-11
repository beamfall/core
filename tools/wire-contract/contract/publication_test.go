package contract

import (
	"net/http"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/server"
)

func TestManagementManifestIncludesArtworkUploadRoute(t *testing.T) {
	manifest := buildManagementManifest()
	for _, route := range manifest.ManagementRoutes {
		if route.Method == http.MethodPost && route.Pattern == "/api/media/artwork-upload/{recordID}" {
			if route.Authorization != "manager-admin-session" ||
				route.Request == nil ||
				route.Request.ContentType != "multipart/form-data" ||
				route.Request.MaxBodyBytes == 0 ||
				route.Success == nil ||
				route.Success.Status != http.StatusCreated ||
				len(route.Request.PathFields) != 1 ||
				len(route.Request.MultipartFields) != 4 ||
				len(route.Errors) == 0 {
				t.Fatalf("artwork-upload route contract is incomplete: %+v", route)
			}
			return
		}
	}
	t.Fatal("management manifest omitted live artwork-upload route")
}

// TestManagementManifestIncludesCompatHandshakeRoute publishes the
// compatibility handshake with its request and response shapes (CORE-1945),
// so native clients can vendor it instead of hand-coding the body.
func TestManagementManifestIncludesCompatHandshakeRoute(t *testing.T) {
	manifest := buildManagementManifest()
	for _, route := range manifest.ManagementRoutes {
		if route.Method != http.MethodPost || route.Pattern != "/api/compat/handshake" {
			continue
		}
		if route.Authorization != "optional-session" || route.Request == nil || route.Request.ContentType != "application/json" ||
			route.Request.MaxBodyBytes == 0 || route.Success == nil || route.Success.Status != http.StatusOK || len(route.Errors) == 0 {
			t.Fatalf("compat handshake route contract is incomplete: %+v", route)
		}
		if got := fieldNames(route.Request.BodyFields); got != "surface appVersion buildID artifactHash coreContractRevRange renderingContractRevRange renderingStamps fixedVocabularies requestedCapabilities developerAPIMajor" {
			t.Errorf("request body fields = %s", got)
		}
		if got := fieldNames(route.Success.Fields); got != "decision decisionID reasonCode disabledCapabilities messageClass" {
			t.Errorf("response fields = %s", got)
		}
		return
	}
	t.Fatal("management manifest omitted the compat handshake route")
}

func fieldNames(fields []server.ManagementFieldContract) string {
	names := make([]string, len(fields))
	for i, field := range fields {
		names[i] = field.Name
	}
	return strings.Join(names, " ")
}

// TestPlaybackInfoNotesEnumerateAudioDeliveries keeps the published
// audioQuality.delivery vocabulary in step with the playback package's
// (CORE-1627): reflection publishes it as a plain string.
func TestPlaybackInfoNotesEnumerateAudioDeliveries(t *testing.T) {
	want := "delivery is the closed vocabulary " + strings.Join(playback.AudioDeliveries(), "|")
	for _, note := range playbackInfoNotes() {
		if strings.Contains(note, want) {
			return
		}
	}
	t.Fatalf("playbackInfoNotes does not state %q", want)
}
