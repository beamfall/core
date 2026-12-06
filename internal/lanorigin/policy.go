package lanorigin

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxTargetBytes = 4096
	maxHeaders     = 32
	maxHeaderBytes = 16 * 1024
)

var forbiddenHeaders = []string{
	"connection", "content-length", "forwarded", "host", "keep-alive", "proxy-authenticate",
	"proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade", "via", "x-forwarded-for",
	"x-forwarded-host", "x-forwarded-proto",
}

type Request struct {
	Method string
	Target string
	Header http.Header
}

func validatePolicy(policy Policy) error {
	if len(policy.Routes) == 0 || len(policy.Routes) > 32 || policy.MaxConcurrent <= 0 || policy.MaxConcurrent > 64 ||
		policy.MaxResponseBytes <= 0 || policy.MaxResponseBytes > 1<<40 ||
		policy.ConnectTimeout <= 0 || policy.ConnectTimeout > 30*time.Second ||
		policy.VerifyTimeout <= 0 || policy.VerifyTimeout > 30*time.Second ||
		policy.HeaderTimeout <= 0 || policy.HeaderTimeout > 30*time.Second ||
		policy.IdleTimeout <= 0 || policy.IdleTimeout > 5*time.Minute ||
		policy.MaxHeaderBytes < 1024 || policy.MaxHeaderBytes > 256*1024 || len(policy.AllowedHeaders) > maxHeaders {
		return ErrInvalidBinding
	}
	for _, name := range policy.AllowedHeaders {
		canonical := http.CanonicalHeaderKey(name)
		if canonical == "" || !validHeaderName(name) || equalFoldAny(name, forbiddenHeaders) {
			return ErrInvalidBinding
		}
	}
	for _, route := range policy.Routes {
		if route.Method != http.MethodGet && route.Method != http.MethodHead {
			return ErrInvalidBinding
		}
		if route.PathPrefix == "" || !utf8.ValidString(route.PathPrefix) || hasControl(route.PathPrefix) || strings.ContainsFunc(route.PathPrefix, unicode.IsSpace) ||
			!strings.HasPrefix(route.PathPrefix, "/") || !strings.HasSuffix(route.PathPrefix, "/") || strings.HasPrefix(route.PathPrefix, "//") ||
			strings.ContainsAny(route.PathPrefix, "?#\\") || strings.Contains(strings.ToLower(route.PathPrefix), "%") || hasDotSegment(route.PathPrefix) {
			return ErrInvalidBinding
		}
		if len(route.AllowedQueryKeys) > 32 {
			return ErrInvalidBinding
		}
		for _, key := range route.AllowedQueryKeys {
			if !validQueryKey(key) {
				return ErrInvalidBinding
			}
		}
	}
	return nil
}

func validateRequest(policy Policy, request Request) error {
	if len(request.Target) == 0 || len(request.Target) > maxTargetBytes || !utf8.ValidString(request.Target) ||
		!strings.HasPrefix(request.Target, "/") || strings.HasPrefix(request.Target, "//") ||
		strings.Contains(request.Target, "\\") || strings.Contains(strings.ToLower(request.Target), "%25") ||
		strings.ContainsAny(request.Target, "\r\n\x00") {
		return ErrBindingRefused
	}
	lowerTarget := strings.ToLower(request.Target)
	if strings.Contains(lowerTarget, "%2f") || strings.Contains(lowerTarget, "%5c") {
		return ErrBindingRefused
	}
	parsed, err := url.ParseRequestURI(request.Target)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.Fragment != "" || parsed.RawFragment != "" || hasDotSegment(parsed.EscapedPath()) {
		return ErrBindingRefused
	}
	decodedPath, err := url.PathUnescape(parsed.EscapedPath())
	if err != nil || hasControl(decodedPath) {
		return ErrBindingRefused
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil || len(query) > 32 {
		return ErrBindingRefused
	}
	matched := false
	for _, route := range policy.Routes {
		if request.Method != route.Method || !strings.HasPrefix(parsed.Path, route.PathPrefix) {
			continue
		}
		allowed := true
		for key, values := range query {
			if !slices.Contains(route.AllowedQueryKeys, key) || len(values) > 8 {
				allowed = false
				break
			}
			for _, value := range values {
				if len(value) > 2048 || !utf8.ValidString(value) || hasControl(value) {
					allowed = false
					break
				}
			}
		}
		if allowed {
			matched = true
			break
		}
	}
	if !matched || len(request.Header) > maxHeaders {
		return ErrBindingRefused
	}
	headerBytes := 0
	for name, values := range request.Header {
		if !validHeaderName(name) || equalFoldAny(name, forbiddenHeaders) || !equalFoldAny(name, policy.AllowedHeaders) || len(values) > 8 {
			return ErrBindingRefused
		}
		for _, value := range values {
			headerBytes += len(name) + len(value) + 4
			if !validHeaderValue(value) || headerBytes > maxHeaderBytes {
				return ErrBindingRefused
			}
		}
	}
	return nil
}

func hasControl(value string) bool {
	return strings.ContainsFunc(value, unicode.IsControl)
}

func validHeaderName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, r := range name {
		if r > unicode.MaxASCII || (!unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("!#$%&'*+-.^_`|~", r)) {
			return false
		}
	}
	return true
}

func validHeaderValue(value string) bool {
	if len(value) > 8192 || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r == '\r' || r == '\n' || r == 0 || (r < 32 && r != '\t') || r == 127 {
			return false
		}
	}
	return true
}

func validQueryKey(key string) bool {
	if key == "" || len(key) > 128 || !utf8.ValidString(key) {
		return false
	}
	for _, r := range key {
		if r > unicode.MaxASCII || (!unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-", r)) {
			return false
		}
	}
	return true
}

func hasDotSegment(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		decoded, err := url.PathUnescape(segment)
		if err != nil || decoded == "." || decoded == ".." {
			return true
		}
	}
	return false
}

func requestError(code string) error {
	return errors.Join(ErrBindingRefused, fmt.Errorf("reason %s", code))
}
