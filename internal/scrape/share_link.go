package scrape

import (
	"net"
	"net/netip"
	"net/url"
	"strings"
	"unicode"
)

// maxShareLinkBytes bounds a shareable link. Longer URLs are almost always
// signed or tracking-laden, and the store column is capped to match.
const maxShareLinkBytes = 2048

// shareLinkCredentialKeys are query-parameter names (compared lower-case, with
// "-" folded to "_") that carry a credential or a signature. A link carrying
// any of them is refused, not stripped: the remainder may still only work for
// the subscriber it was minted for.
var shareLinkCredentialKeys = map[string]bool{
	"key": true, "apikey": true, "api_key": true, "access_key": true, "accesskey": true,
	"token": true, "access_token": true, "accesstoken": true, "auth": true, "auth_token": true,
	"authorization": true, "bearer": true, "jwt": true, "password": true, "passwd": true,
	"pass": true, "pwd": true, "secret": true, "client_secret": true, "sig": true,
	"signature": true, "session": true, "sessionid": true, "session_id": true, "sid": true,
	"credential": true, "credentials": true, "code": true, "ticket": true, "hash": true,
	"hmac": true, "expires": true, "x_amz_signature": true, "x_amz_credential": true,
	"x_amz_security_token": true, "x_goog_signature": true, "x_goog_credential": true,
	"policy": true, "key_pair_id": true, "uid": true, "user": true, "username": true,
	"login": true, "email": true, "private": true, "subscriber": true, "subscription": true,
}

// shareLinkCredentialFragments catch key names the exact list misses
// ("feed_token", "authKey", "X-Amz-Signature").
var shareLinkCredentialFragments = []string{"token", "auth", "secret", "passw", "signature", "apikey", "api_key", "credential", "session"}

// privateHostSuffixes are DNS names that only resolve inside a home or
// corporate network.
var privateHostSuffixes = []string{".localhost", ".local", ".internal", ".lan", ".home", ".home.arpa", ".corp", ".intranet", ".private", ".localdomain", ".test", ".invalid", ".example"}

// PublicShareLink returns raw when it is a link anyone may be given: an
// absolute http(s) URL on a public host, with no userinfo, no credential-like
// query or fragment parameters and no token-like path segment. Anything else
// returns "", never a stripped variant: a link that needed a credential once
// may still identify the subscriber, so it is refused whole.
func PublicShareLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxShareLinkBytes || strings.ContainsFunc(raw, unicode.IsControl) || strings.ContainsAny(raw, " \\") {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.User != nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return ""
	}
	if !publicShareHost(parsed.Hostname()) {
		return ""
	}
	if port := parsed.Port(); port != "" && port != "80" && port != "443" {
		return ""
	}
	if credentialQuery(parsed.RawQuery) || credentialQuery(parsed.EscapedFragment()) {
		return ""
	}
	for _, segment := range strings.FieldsFunc(parsed.EscapedPath(), func(r rune) bool { return r == '/' || r == '.' }) {
		if tokenLikeSegment(segment) {
			return ""
		}
	}
	return raw
}

func publicShareHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() {
			return false
		}
		return IsPublicRoutableIP(net.IP(addr.AsSlice()))
	}
	// A single-label name ("nas", "router") resolves only on a local network.
	if !strings.Contains(host, ".") || host == "localhost" {
		return false
	}
	for _, suffix := range privateHostSuffixes {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return true
}

func credentialQuery(raw string) bool {
	if raw == "" {
		return false
	}
	for _, pair := range strings.FieldsFunc(raw, func(r rune) bool { return r == '&' || r == ';' }) {
		name, _, _ := strings.Cut(pair, "=")
		if decoded, err := url.QueryUnescape(name); err == nil {
			name = decoded
		}
		name = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "-", "_")
		if shareLinkCredentialKeys[name] {
			return true
		}
		for _, fragment := range shareLinkCredentialFragments {
			if strings.Contains(name, fragment) {
				return true
			}
		}
	}
	return false
}

// tokenLikeSegment reports a path segment (split on "/" and ".") that looks
// like an embedded secret such as a private-feed key or a signed path: at least
// 24 characters of letters and digits, mixing both, with no word separators.
// Slugs ("my-show-episode-12", "show_notes_for_part_2") and plain numeric ids
// pass.
func tokenLikeSegment(segment string) bool {
	if len(segment) < 24 || strings.Count(segment, "_") > 1 {
		return false
	}
	letters, digits := 0, 0
	for _, r := range segment {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			letters++
		case r == '_' || r == '=' || r == '%':
			// base64url and padded tokens
		default:
			return false
		}
	}
	return letters > 0 && digits > 0
}
