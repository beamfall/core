package server

import (
	"net/http"
	"strings"
	"time"
)

// securityTxtPath is the RFC 9116 location for a machine-readable
// vulnerability disclosure contact (GCR-037-C, ADR-0167 §4).
const securityTxtPath = "/.well-known/security.txt"

// securityTxtContacts are the public intake channels published in SECURITY.md.
// TestSecurityTxtContactsMatchSecurityPolicy keeps the two in lockstep.
var securityTxtContacts = []string{
	"mailto:security@beamfall.com",
	"https://github.com/Beamfall/core/security/advisories/new",
}

const securityTxtPolicy = "https://github.com/Beamfall/core/blob/main/SECURITY.md"

// securityTxtValidity bounds Expires: RFC 9116 §2.5.5 recommends less than a
// year. The contacts ship in the binary, so they are vouched for as of the
// build date and a long-unupdated server says so by expiring.
const securityTxtValidity = 364 * 24 * time.Hour

// securityTxt renders the RFC 9116 document. Expires counts from the release
// build date; a build with no recorded date (a development build) counts from
// now.
func securityTxt(buildDate string, now time.Time) string {
	from := now.UTC()
	if built, err := time.Parse(time.RFC3339, buildDate); err == nil {
		from = built.UTC()
	}
	var b strings.Builder
	for _, contact := range securityTxtContacts {
		b.WriteString("Contact: " + contact + "\n")
	}
	b.WriteString("Expires: " + from.Add(securityTxtValidity).Format(time.RFC3339) + "\n")
	b.WriteString("Policy: " + securityTxtPolicy + "\n")
	b.WriteString("Preferred-Languages: en\n")
	return b.String()
}

// securityTxt serves the public vulnerability disclosure contact. It exposes
// no library content and resolves no session.
func (s *Server) securityTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(securityTxt(s.buildIdentity.BuildDate, time.Now())))
}
