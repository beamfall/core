package graph

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestResponseJSONEncodingPreservesEmptyDataAndUsesPooledBuffers(t *testing.T) {
	t.Parallel()
	emptyData := response{Data: map[string]any{}}
	rawEmpty, err := json.Marshal(emptyData)
	if err != nil {
		t.Fatalf("json.Marshal(emptyData): %v", err)
	}
	if string(rawEmpty) != `{"data":{}}` {
		t.Fatalf("Marshal(emptyData) = %s, want {\"data\":{}}", rawEmpty)
	}

	errOnly := response{Errors: []graphError{newGraphError(ErrorCodeInvalid, "bad")}}
	rawErr, err := json.Marshal(errOnly)
	if err != nil {
		t.Fatalf("json.Marshal(errOnly): %v", err)
	}
	if strings.Contains(string(rawErr), `"data"`) {
		t.Fatalf("Marshal(errOnly) = %s, must omit nil data", rawErr)
	}

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			writeJSON(rec, http.StatusOK, response{
				Data: map[string]any{"index": idx, "ok": true},
			})
			if rec.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", rec.Code)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}
			var decoded map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
				t.Errorf("unmarshal writeJSON output: %v", err)
			}
		}(i)
	}
	wg.Wait()

	// Oversized payloads still encode cleanly without corrupting subsequent pooled writes.
	largeRec := httptest.NewRecorder()
	largeText := strings.Repeat("a", maxPooledJSONBufferBytes+1024)
	writeJSON(largeRec, http.StatusOK, response{Data: map[string]any{"blob": largeText}})
	if largeRec.Code != http.StatusOK || !strings.Contains(largeRec.Body.String(), largeText) {
		t.Fatalf("oversized writeJSON failed: status=%d len=%d", largeRec.Code, largeRec.Body.Len())
	}

	emptyRec := httptest.NewRecorder()
	writeJSON(emptyRec, http.StatusOK, emptyData)
	if got := strings.TrimSpace(emptyRec.Body.String()); got != `{"data":{}}` {
		t.Fatalf("writeJSON(emptyData) = %q, want {\"data\":{}}", got)
	}
}
