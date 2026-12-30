package graph

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/logtail"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestDiagnosticsBundleScrubsSecretClasses (CORE-0682, GCR-033-A): every
// secret class the diagnostics bundle can carry is seeded into its inputs
// through the operator logger, the bundle is read with profiles on, and none
// of the seeded values may appear anywhere in the response. Removing any
// scrubber in internal/redact turns this red.
func TestDiagnosticsBundleScrubsSecretClasses(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	allowAgentAccess(t, handler)
	handler.SetAgentAccess(auth.AgentAccessAgent, true)
	ring := logtail.NewRing(256)
	handler.SetServerLogs(ring)
	logger := slog.New(logtail.NewTextHandler(io.Discard, ring, nil))

	// Each seed is a distinct value that must not survive in any form.
	seeds := map[string]string{ // #nosec G101 -- fake seeds the scrub must remove, not credentials.
		"beamfall api key":        "bfk_SEEDapikey0682x",
		"jellyfin compat key":     "bfj_SEEDcompatkey0682x",
		"bearer token":            "SEEDbearer0682x",
		"basic credentials":       "U0VFRGJhc2ljMDY4Mng6cHc=",
		"stream token query":      "SEEDstreamtoken0682x",
		"refresh token attr":      "SEEDrefresh0682x",
		"password attr":           "SEEDpassword0682x",
		"grouped password attr":   "SEEDdbpassword0682x",
		"session cookie attr":     "SEEDcookie0682x",
		"cookie header text":      "SEEDsetcookie0682x",
		"webhook secret":          "SEEDwebhooksecret0682x",
		"device secret":           "SEEDdevicesecret0682x",
		"pairing code":            "SEEDpairing0682x",
		"recovery key":            "SEEDrecovery0682x",
		"signed https url":        "SEEDsignature0682x",
		"signed stream path":      "SEEDstreampath0682x",
		"credential query param":  "SEEDqueryPassword0682x",
		"url userinfo":            "SEEDuserinfo0682x",
		"email":                   "seed.person0682x@example.org",
		"unix home user":          "seeduser0682x",
		"mac home user":           "seedmac0682x",
		"windows home user":       "seedwin0682x",
		"ipv4 address":            "198.51.100.77",
		"ipv6 address":            "2001:db8::682",
		"ipv4 address and port":   "203.0.113.68:8096",
		"private endpoint origin": "nas-seed0682x.internal",
	}

	logger.Info("api request", "key", seeds["beamfall api key"], "compat", "integration "+seeds["jellyfin compat key"])
	logger.Warn("upstream refused", "authorization", "Bearer "+seeds["bearer token"], "err", errors.New("401 for Basic "+seeds["basic credentials"]))
	logger.Info("stream opened", "path", "/api/stream/42?token="+seeds["stream token query"])
	logger.Info("oauth refresh", "refresh_token", seeds["refresh token attr"], "password", seeds["password attr"])
	logger.WithGroup("db").Error("connect failed", "password", seeds["grouped password attr"])
	logger.Info("login", "cookie", "beamfall_session="+seeds["session cookie attr"])
	logger.Warn("proxy dump", "err", errors.New("upstream replied Set-Cookie: sid="+seeds["cookie header text"]+"; Path=/"))
	logger.Info("webhook saved", "webhook_secret", seeds["webhook secret"], "device_secret", seeds["device secret"])
	logger.Info("pairing started", "pairing_code", seeds["pairing code"], "recovery_key", seeds["recovery key"])
	logger.Warn("artwork fetch failed", "err", errors.New("GET https://"+seeds["private endpoint origin"]+"/a.jpg?X-Amz-Signature="+seeds["signed https url"]+": 403"))
	logger.Info("direct play", "url", "/api/media/"+seeds["signed stream path"]+"/file.mkv")
	logger.Warn("live source failed", "err", errors.New("rtsp source /live/cam?password="+seeds["credential query param"]+" timed out"))
	logger.Warn("share unreachable", "source", "smb://admin:"+seeds["url userinfo"]+"@nas/media")
	logger.Info("invite sent", "to", seeds["email"])
	logger.Info("scan root", "path", "/home/"+seeds["unix home user"]+"/media", "other", "/Users/"+seeds["mac home user"]+"/Movies")
	logger.Info("windows root", "path", `C:\Users\`+seeds["windows home user"]+`\Videos`)
	logger.Info("client connected", "remote", seeds["ipv4 address"], "v6", seeds["ipv6 address"], "dial", seeds["ipv4 address and port"])

	const body = `{"query":"query B($profiles:[String!]){ diagnosticsBundle(profiles:$profiles) { version revision goVersion os arch startedAt uptimeSeconds goroutines cpus memory { heapAlloc } logs { available capacity lines } profiles { name text truncated } } }","variables":{"profiles":["goroutine","heap","allocs","block","mutex","threadcreate"]}}`
	data, errs := post(t, handler, body, tokenAuthorizer(t, st, store.APITokenAccessAgent))
	if len(errs) != 0 {
		t.Fatalf("diagnosticsBundle errors = %#v", errs)
	}
	var bundle DiagnosticsBundleInfo
	if err := json.Unmarshal(data["diagnosticsBundle"], &bundle); err != nil {
		t.Fatal(err)
	}
	if !bundle.Logs.Available || len(bundle.Logs.Lines) < 17 || len(bundle.Profiles) != 6 {
		t.Fatalf("bundle carries %d log lines and %d profiles, want every seeded line and profile", len(bundle.Logs.Lines), len(bundle.Profiles))
	}
	raw := string(data["diagnosticsBundle"])
	for class, seed := range seeds {
		// JSON escaping must not hide a surviving value: check the decoded
		// text of every carried line and profile as well as the raw body.
		if strings.Contains(raw, seed) || bundleContains(bundle, seed) {
			t.Errorf("%s %q survives in the diagnostics bundle", class, seed)
		}
	}
	// A source build (no -trimpath) puts the builder's home directory into
	// every goroutine and heap frame; the user segment must still be gone.
	homeUser := regexp.MustCompile(`(?:/(?:Users|home)/|[A-Za-z]:\\+Users\\+)([^/\\\s"'=]+)`)
	for _, text := range bundleTexts(bundle) {
		for _, m := range homeUser.FindAllStringSubmatch(text, -1) {
			if m[1] != "[USER]" {
				t.Errorf("home directory user %q survives in the diagnostics bundle", m[1])
				break
			}
		}
	}
}

func bundleTexts(bundle DiagnosticsBundleInfo) []string {
	texts := append([]string{}, bundle.Logs.Lines...)
	for _, profile := range bundle.Profiles {
		texts = append(texts, profile.Text)
	}
	return texts
}

func bundleContains(bundle DiagnosticsBundleInfo, seed string) bool {
	for _, text := range bundleTexts(bundle) {
		if strings.Contains(text, seed) {
			return true
		}
	}
	return false
}
