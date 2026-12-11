//go:build io_e2e

package ioe2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/auth"
)

// TestFsArtworkCacheJourney uploads a real PNG image to /api/media/artwork/upload
// for a scanned, cataloged Media item and pins the uploaded candidate through
// pinArtworkCandidate, proving both durable artwork-cache writes under
// <DataDir>/artwork/<mediaID>/: the content-addressed kept upload original at
// uploads/<sha256>.bin (KeepUploadedCandidate) with byte-identical content, and
// the published slot file (poster.jpg).
//
// io:fs-artwork-cache
func TestFsArtworkCacheJourney(t *testing.T) {
	h, dataDir, root := scanRealMediaRoot(t)
	client := devManagerHeaders(h.Client)

	mediaID, _ := findScannedMediaFile(t, client, root, "clip.mp4")

	const slot = "poster"
	uploaded := testArtworkPNG(t, 16, 16)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("mediaID", mediaID); err != nil {
		t.Fatalf("write mediaID field: %v", err)
	}
	if err := mw.WriteField("slot", slot); err != nil {
		t.Fatalf("write slot field: %v", err)
	}
	fw, err := mw.CreateFormFile("file", "poster.png")
	if err != nil {
		t.Fatalf("create multipart file part: %v", err)
	}
	if _, err := fw.Write(uploaded); err != nil {
		t.Fatalf("write PNG bytes to multipart part: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	uploadResp := client.WithHeader(auth.CSRFHeader, "1").
		POST("/api/media/artwork/upload", mw.FormDataContentType(), body.String())
	if uploadResp.Status != http.StatusOK {
		t.Fatalf("POST /api/media/artwork/upload status = %d, want 200\n%s", uploadResp.Status, uploadResp.Body())
	}
	var uploadOut struct {
		Uploaded bool `json:"uploaded"`
	}
	uploadResp.JSON(&uploadOut)
	if !uploadOut.Uploaded {
		t.Fatalf("POST /api/media/artwork/upload body = %s, want uploaded:true", uploadResp.Body())
	}

	listQ := `query($mediaID:String!,$slot:String!){ artworkCandidates(mediaID:$mediaID, slot:$slot){ id slot applied } }`
	listResp := client.POST("/api/graphql", "application/json",
		graphqlBody(t, listQ, map[string]any{"mediaID": mediaID, "slot": slot}))
	var listOut struct {
		Data struct {
			ArtworkCandidates []struct {
				ID      string `json:"id"`
				Slot    string `json:"slot"`
				Applied bool   `json:"applied"`
			} `json:"artworkCandidates"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	listResp.JSON(&listOut)
	if len(listOut.Errors) != 0 {
		t.Fatalf("artworkCandidates errors: %+v", listOut.Errors)
	}
	var candidateID string
	for _, c := range listOut.Data.ArtworkCandidates {
		if c.Applied {
			candidateID = c.ID
			break
		}
	}
	if candidateID == "" {
		t.Fatalf("artworkCandidates(%s, %s) returned no applied candidate after upload: %+v", mediaID, slot, listOut.Data.ArtworkCandidates)
	}

	pinQ := `mutation($mediaID:String!,$slot:String!,$candidateID:String!){ pinArtworkCandidate(mediaID:$mediaID, slot:$slot, candidateID:$candidateID){ id slot applied } }`
	pinResp := client.POST("/api/graphql", "application/json",
		graphqlBody(t, pinQ, map[string]any{
			"mediaID":     mediaID,
			"slot":        slot,
			"candidateID": candidateID,
		}))
	var pinOut struct {
		Data struct {
			PinArtworkCandidate struct {
				ID      string `json:"id"`
				Slot    string `json:"slot"`
				Applied bool   `json:"applied"`
			} `json:"pinArtworkCandidate"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	pinResp.JSON(&pinOut)
	if len(pinOut.Errors) != 0 {
		t.Fatalf("pinArtworkCandidate errors: %+v", pinOut.Errors)
	}
	if got := pinOut.Data.PinArtworkCandidate; got.ID != candidateID || got.Slot != slot || !got.Applied {
		t.Fatalf("pinArtworkCandidate = %+v, want applied candidate %s on slot %s", got, candidateID, slot)
	}

	sum := sha256.Sum256(uploaded)
	keptPath := filepath.Join(dataDir, "artwork", mediaID, "uploads", hex.EncodeToString(sum[:])+".bin")
	keptBytes, err := os.ReadFile(keptPath) // #nosec G304 -- test-owned temp data dir
	if err != nil {
		t.Fatalf("read kept uploaded artwork %s: %v", keptPath, err)
	}
	if !bytes.Equal(keptBytes, uploaded) {
		t.Fatalf("kept uploaded artwork %s holds %d bytes, want byte-identical %d uploaded bytes", keptPath, len(keptBytes), len(uploaded))
	}

	slotPath := filepath.Join(dataDir, "artwork", mediaID, slot+".jpg")
	requireNonEmptyFile(t, slotPath)
}

func testArtworkPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.NRGBA{R: 200, G: 80, B: 96, A: 255}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode PNG artwork: %v", err)
	}
	return buf.Bytes()
}
