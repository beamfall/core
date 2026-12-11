// Package redact removes secrets and identifying details from operator text
// before it leaves the process: job failure messages, and the recent server
// log lines the console reads (CORE-1716).
package redact

import (
	"net/netip"
	"regexp"
	"sort"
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

// LibraryMarker replaces a path inside a Library root folder.
const LibraryMarker = "[LIBRARY]"

// LibraryPaths returns s with every path inside one of roots replaced by
// LibraryMarker, root and remainder together: folder and file names in a
// Library are the operator's own data and stay on the server (CORE-2015).
// A root is matched as written, as LogLine leaves it (a home folder root
// keeps only [USER]), and with the doubled backslashes of a quoted log value.
// Inside a quoted value the path runs to the closing quote, so a name with
// spaces is removed whole; elsewhere it runs to the next space or quote. It
// fails closed: text after a path in the same quoted value goes too.
func LibraryPaths(s string, roots []string) string {
	needles := libraryNeedles(roots)
	if len(needles) == 0 {
		return s
	}
	var b strings.Builder
	done := 0
	for {
		start, needle := nextLibraryPath(s, done, needles)
		if start < 0 {
			break
		}
		b.WriteString(s[done:start])
		b.WriteString(LibraryMarker)
		done = libraryPathEnd(s, start, start+len(needle))
	}
	if done == 0 {
		return s
	}
	b.WriteString(s[done:])
	return b.String()
}

// libraryNeedles returns every form a root may take in a kept log line,
// longest first so a nested root never leaves its parent's tail behind. A
// root that trims to nothing (the filesystem root) is skipped: it would match
// every absolute path, URL paths included.
func libraryNeedles(roots []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	for _, root := range roots {
		root = strings.TrimRight(root, `/\`)
		if len(root) < 2 || (len(root) == 2 && root[1] == ':') {
			continue
		}
		for _, form := range []string{root, LogLine(root)} {
			add(form)
			add(strings.ReplaceAll(form, `\`, `\\`))
		}
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// nextLibraryPath finds the earliest needle at or after from that ends on a
// path boundary, so /media/tv never matches inside /media/tv2.
func nextLibraryPath(s string, from int, needles []string) (int, string) {
	best, bestNeedle := -1, ""
	for _, needle := range needles {
		for at := from; at < len(s); {
			i := strings.Index(s[at:], needle)
			if i < 0 {
				break
			}
			i += at
			if end := i + len(needle); end == len(s) || !pathNameByte(s[end]) {
				if best < 0 || i < best {
					best, bestNeedle = i, needle
				}
				break
			}
			at = i + 1
		}
	}
	return best, bestNeedle
}

func pathNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '-' || c == '_' || c == '.' || c == '~' || c >= 0x80
}

// libraryPathEnd returns where the path that starts at start ends: at the
// closing quote when start sits inside a quoted value, else at the next space
// or quote.
func libraryPathEnd(s string, start, from int) int {
	if insideQuote(s[:start]) {
		for i := from; i < len(s); i++ {
			switch s[i] {
			case '\\':
				i++
			case '"':
				return i
			}
		}
		return len(s)
	}
	if i := strings.IndexAny(s[from:], " \t\r\n\"'"); i >= 0 {
		return from + i
	}
	return len(s)
}

// insideQuote reports whether prefix leaves a double-quoted value open.
func insideQuote(prefix string) bool {
	open := false
	for i := 0; i < len(prefix); i++ {
		switch {
		case open && prefix[i] == '\\':
			i++
		case prefix[i] == '"':
			open = !open
		}
	}
	return open
}
