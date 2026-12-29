package graph

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/logtail"
	"github.com/beamfall/core/internal/store/storetest"
)

// serverLogs is Admin-Session gated, returns the newest redacted lines oldest
// first, honours limit, and reports a missing tail as unavailable rather than
// failing.
func TestServerLogsFieldIsAdminGatedAndRedacted(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)

	const (
		all     = `{"query":"query ServerLogs { serverLogs { available capacity lines } }"}`
		limited = `{"query":"query ServerLogs($limit: Int) { serverLogs(limit: $limit) { available lines } }","variables":{"limit":1}}`
	)
	if _, errs := postLibraryTrash(t, handler, all); len(errs) == 0 || errs[0] != "admin session required" {
		t.Fatalf("serverLogs without an Admin Session: errors = %q", errs)
	}
	openManagerAdminSession(t, st)

	var info ServerLogsInfo
	data, errs := postLibraryTrash(t, handler, all)
	if len(errs) != 0 || json.Unmarshal(data["serverLogs"], &info) != nil || info.Available || len(info.Lines) != 0 {
		t.Fatalf("serverLogs with no tail = %s, errors %q", data["serverLogs"], errs)
	}

	ring := logtail.NewRing(10)
	_, _ = ring.Write([]byte("level=INFO msg=started addr=192.0.2.4:8096\nlevel=WARN msg=denied token=abc123\n"))
	handler.SetServerLogs(ring)

	data, errs = postLibraryTrash(t, handler, all)
	if len(errs) != 0 || json.Unmarshal(data["serverLogs"], &info) != nil {
		t.Fatalf("serverLogs = %s, errors %q", data["serverLogs"], errs)
	}
	want := []string{"level=INFO msg=started addr=[IP]", "level=WARN msg=denied token=[REDACTED]"}
	if !info.Available || info.Capacity != 10 || len(info.Lines) != 2 || info.Lines[0] != want[0] || info.Lines[1] != want[1] {
		t.Fatalf("serverLogs = %+v, want lines %q", info, want)
	}

	data, errs = postLibraryTrash(t, handler, limited)
	info = ServerLogsInfo{}
	if len(errs) != 0 || json.Unmarshal(data["serverLogs"], &info) != nil || len(info.Lines) != 1 || info.Lines[0] != want[1] {
		t.Fatalf("serverLogs(limit: 1) = %s, errors %q", data["serverLogs"], errs)
	}
}

// Everything that leaves the server in a log read or a diagnostics bundle is
// scrubbed of tokens, keys, emails, IP addresses and paths inside a Library
// root, filtered reads included (CORE-2015). The raw values are written to
// the tail unredacted, so removing any redaction step fails this test.
func TestServerLogsAndDiagnosticsBundleScrubSensitiveValues(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	if _, err := st.CreateLibraryWithRoots(context.Background(), "Movies", false, "demo", "profile-default", []string{"/srv/media/Movies/"}, ""); err != nil {
		t.Fatal(err)
	}
	openManagerAdminSession(t, st)
	ring := logtail.NewRing(20)
	_, _ = ring.Write([]byte(strings.Join([]string{
		`level=WARN msg="probe failed" err="open /srv/media/Movies/Private Family Trip/clip.mkv: no such file"`,
		`level=INFO msg=probe path=/srv/media/Movies/Secret.Title.2021/a.mkv requestID=r1`,
		`level=WARN msg="auth refused" authorization="Bearer sess-AAAA1111" key=bfk_KEYVALUE22 api_key=PLAINKEY33`,
		`level=INFO msg=invite email=owner.person@example.org client=203.0.113.9:51234 peer=2001:db8::7`,
		"",
	}, "\n")))
	handler.SetServerLogs(ring)
	secrets := []string{"Private Family", "clip.mkv", "Secret.Title", "/srv/media/Movies", "sess-AAAA1111", "bfk_KEYVALUE22", "PLAINKEY33", "owner.person", "example.org", "203.0.113.9", "2001:db8::7"}
	assertScrubbed := func(what string, lines []string) {
		t.Helper()
		joined := strings.Join(lines, "\n")
		if len(lines) == 0 {
			t.Fatalf("%s returned no lines", what)
		}
		for _, secret := range secrets {
			if strings.Contains(joined, secret) {
				t.Errorf("%s leaks %q:\n%s", what, secret, joined)
			}
		}
	}

	reads := map[string]string{
		"serverLogs":           `{"query":"query L { serverLogs { lines } }"}`,
		"serverLogs(contains)": `{"query":"query L($c: String) { serverLogs(contains: $c) { lines } }","variables":{"c":"probe"}}`,
	}
	for what, body := range reads {
		data, errs := postLibraryTrash(t, handler, body)
		var info ServerLogsInfo
		if len(errs) != 0 || json.Unmarshal(data["serverLogs"], &info) != nil {
			t.Fatalf("%s = %s, errors %q", what, data["serverLogs"], errs)
		}
		assertScrubbed(what, info.Lines)
	}

	if !auth.AgentAPICompiled {
		return
	}
	exposeAgentFields(handler)
	data, errs := postLibraryTrash(t, handler, `{"query":"query B { diagnosticsBundle { version logs { lines } } }"}`)
	var bundle DiagnosticsBundleInfo
	if len(errs) != 0 || json.Unmarshal(data["diagnosticsBundle"], &bundle) != nil {
		t.Fatalf("diagnosticsBundle = %s, errors %q", data["diagnosticsBundle"], errs)
	}
	assertScrubbed("diagnosticsBundle", bundle.Logs.Lines)
}
