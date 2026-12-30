package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSecurityTxtServesRFC9116Contact(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, securityTxtPath, nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/plain; charset=utf-8 (RFC 9116 §3)", got)
	}
	fields := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(rec.Body.String()), "\n") {
		name, value, ok := strings.Cut(line, ": ")
		if !ok {
			t.Fatalf("malformed line %q", line)
		}
		fields[name] = append(fields[name], value)
	}
	if len(fields["Contact"]) == 0 {
		t.Fatal("no Contact field (RFC 9116 §2.5.3 requires one)")
	}
	if n := len(fields["Expires"]); n != 1 {
		t.Fatalf("Expires appears %d times, want exactly once (RFC 9116 §2.5.5)", n)
	}
	expires, err := time.Parse(time.RFC3339, fields["Expires"][0])
	if err != nil {
		t.Fatalf("Expires %q is not RFC 3339: %v", fields["Expires"][0], err)
	}
	// newTestServer carries no build date, so Expires counts from now.
	if until := time.Until(expires); until <= 0 || until >= 365*24*time.Hour {
		t.Fatalf("Expires %s is %s away, want in the future and under a year", expires, until)
	}
	if got := fields["Policy"]; len(got) != 1 || got[0] != securityTxtPolicy {
		t.Fatalf("Policy = %q, want [%q]", got, securityTxtPolicy)
	}
	if got := routeAccessClass(http.MethodGet, securityTxtPath); got != AccessInternalOnly {
		t.Fatalf("access class = %q, want internal-only", got)
	}
}

func TestSecurityTxtExpiresCountsFromBuildDate(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	body := securityTxt("2026-12-01T10:00:00Z", now)
	if want := "Expires: 2027-11-30T10:00:00Z\n"; !strings.Contains(body, want) {
		t.Fatalf("body lacks %q (build date + 364 days, even when that has passed):\n%s", want, body)
	}
	body = securityTxt("", now)
	if want := "Expires: 2030-12-31T00:00:00Z\n"; !strings.Contains(body, want) {
		t.Fatalf("development build body lacks %q:\n%s", want, body)
	}
}

// TestSecurityTxtContactsMatchSecurityPolicy keeps the machine-readable
// contacts and the human-readable policy in lockstep: each contact must appear
// in SECURITY.md.
func TestSecurityTxtContactsMatchSecurityPolicy(t *testing.T) {
	t.Parallel()
	policy, err := os.ReadFile("../../SECURITY.md")
	if err != nil {
		t.Fatalf("read SECURITY.md: %v", err)
	}
	for _, contact := range securityTxtContacts {
		if !strings.Contains(string(policy), strings.TrimPrefix(contact, "mailto:")) {
			t.Errorf("security.txt contact %q is not published in SECURITY.md", contact)
		}
	}
}
