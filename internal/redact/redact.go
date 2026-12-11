// Package redact removes secrets and identifying details from operator text
// before it leaves the process: job failure messages, and the recent server
// log lines the console reads (CORE-1716).
package redact

import (
	"net/netip"
	"regexp"
	"strings"
)

// Marker replaces a redacted secret. Log consumers still see a non-empty
// diagnostic token where the value was.
const Marker = "[REDACTED]"

// secretPatterns matches known secret classes:
//   - Beamfall API keys (bfk_…) and Jellyfin compat integration keys (bfj_…)
//   - Authorization header values (Bearer …, Basic …)
//   - URL query tokens (?token=…, &token=…)
//   - Stream and pack content paths (/api/media/…, /api/pack/…)
//   - Private endpoint URLs (http:// and https://)
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(bf[kj]_[A-Za-z0-9_-]+)`),
	regexp.MustCompile(`(?i)(Bearer\s+\S+)`),
	regexp.MustCompile(`(?i)(Basic\s+\S+)`),
	regexp.MustCompile(`(?i)([?&]token=[^&\s"']+)`),
	regexp.MustCompile(`(?i)(/api/media/[^\s"']+)`),
	regexp.MustCompile(`(?i)(/api/pack/[^\s"']+)`),
	regexp.MustCompile(`(?i)(https?://[^\s"']+)`),
}

// secretValues matches secrets whose label stays readable; only the value is
// replaced:
//   - credentials in a URL's userinfo (smb://user:pass@host, rtsp://…@cam)
//   - Cookie and Set-Cookie header text inside an error or dumped header
//   - credential query parameters on any URL or path (?password=…, &sig=…)
var secretValues = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://)[^\s/?#@"']+@`), "${1}" + Marker + "@"},
	{regexp.MustCompile(`(?i)(\b(?:set-)?cookie:\s*)[^"\r\n]+`), "${1}" + Marker},
	{regexp.MustCompile(`(?i)([?&](?:access_token|api_?key|apikey|auth|key|pass|passwd|password|secret|sig|signature|x-amz-signature)=)[^&\s"']+`), "${1}" + Marker},
}

// Secrets returns s with every known secret class replaced by Marker.
func Secrets(s string) string {
	for _, value := range secretValues {
		s = value.re.ReplaceAllString(s, value.repl)
	}
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, Marker)
	}
	return s
}

// secretAttr matches a key=value pair whose key names a secret, as the slog
// text handler writes it: the value is either a quoted string or runs to the
// next space.
var secretAttr = regexp.MustCompile(`(?i)\b([\w.-]*(?:secret|password|passwd|passphrase|token|api_?key|apikey|authorization|cookie|credential|private_?key|recovery_?key|pairing_?code|enrollment_?code)[\w.-]*)=("(?:[^"\\]|\\.)*"|\S+)`)

// homePaths matches the user-name segment of a home directory path, on Unix
// (/Users/name, /home/name) and Windows (C:\Users\name, also with the
// doubled backslashes of a quoted log value).
var homePaths = []*regexp.Regexp{
	regexp.MustCompile(`(/(?:Users|home)/)[^/\s"'=]+`),
	regexp.MustCompile(`(?i)([A-Z]:(?:\\\\|\\)Users(?:\\\\|\\))[^\\\s"']+`),
}

// UserMarker replaces the user name in a home directory path.
const UserMarker = "[USER]"

// HomePaths returns s with the user segment of every home directory path
// replaced by UserMarker. Runtime profiles from a build without -trimpath
// carry the builder's home directory in every frame.
func HomePaths(s string) string {
	for _, re := range homePaths {
		s = re.ReplaceAllString(s, "${1}"+UserMarker)
	}
	return s
}

// EmailMarker replaces an email address.
const EmailMarker = "[EMAIL]"

// emailAddress matches an address with a dotted domain. Module paths with an
// @version (golang.org/x/net@v0.30.0) do not match: the version has no
// letter-only top-level label.
var emailAddress = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}\b`)

// IPMarker replaces an IP address.
const IPMarker = "[IP]"

// ipCandidate finds runs that could hold an IPv4 or IPv6 address, with an
// optional port or zone. Each run is confirmed with netip before it is
// replaced, so times, durations and hashes stay readable.
var ipCandidate = regexp.MustCompile(`\[?[0-9A-Fa-f.:]*[.:][0-9A-Fa-f.:]*(?:%[0-9A-Za-z]+)?(?:\](?::[0-9]+)?)?`)

// LogLine returns one server log line with every secret, home-directory user
// name, email and IP address removed: the known secret classes, the value of
// any attribute whose key names a secret, the user segment of a home path, any
// email address, and any IPv4 or IPv6 address. It fails closed: a version
// string shaped like an IPv4 address is redacted too.
func LogLine(s string) string {
	s = Secrets(s)
	s = secretAttr.ReplaceAllString(s, "${1}="+Marker)
	s = HomePaths(s)
	s = emailAddress.ReplaceAllString(s, EmailMarker)
	return ipCandidate.ReplaceAllStringFunc(s, redactIP)
}

// redactIP replaces a candidate run when it parses as an address, an
// address and port, or either followed by trailing punctuation.
func redactIP(run string) string {
	core := strings.TrimRight(run, ".:")
	tail := run[len(core):]
	if isAddress(core) {
		return IPMarker + tail
	}
	// A label glued to the address with a colon ("client:10.0.0.7:443", or a
	// label ending in hex letters such as "feed:10.0.0.7") lands in the same
	// run as the address. Redact the address behind the label's colon rather
	// than leaving it, keeping the label readable.
	for i := 0; i < len(core); i++ {
		if core[i] == ':' && isAddress(core[i+1:]) {
			return core[:i+1] + IPMarker + tail
		}
	}
	return run
}

func isAddress(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	_, err := netip.ParseAddrPort(s)
	return err == nil
}
