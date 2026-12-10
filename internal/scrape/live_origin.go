package scrape

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// LiveOriginHeader is one request header a live origin needs (a tuner's API
// key, a provider session cookie). Values are secrets: they are set on the
// request and never logged or returned in an error.
type LiveOriginHeader struct {
	Name  string
	Value string
}

// pinnedOriginKey marks a request whose headers carry origin secrets. A
// redirect from such a request stays on its origin exactly like a request
// with an Authorization header (CORE-0745): Go forwards custom headers across
// origins, so without the pin a redirect could hand a tuner key to any host.
type pinnedOriginKey struct{}

// OpenLiveOrigin opens a live origin stream through the same egress SSRF gate
// as every other server-side fetch (ADR-0244 D4): the URL is vetted, the
// dialer refuses non-public addresses, every redirect hop is re-vetted, and a
// request carrying headers is pinned to its origin. The stream client has no
// whole-request deadline, so the body can run for as long as the live session
// does; ctx ends it. Errors never embed the URL or a header value.
func (e *Engine) OpenLiveOrigin(ctx context.Context, rawURL string, headers []LiveOriginHeader) (io.ReadCloser, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("scrape: invalid request URL")
	}
	if err := e.vetURL(parsed); err != nil {
		return nil, err
	}
	if len(headers) > 0 {
		ctx = context.WithValue(ctx, pinnedOriginKey{}, true)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, safeFetchError("building request", err)
	}
	req.Header.Set("User-Agent", e.userAgent)
	for _, header := range headers {
		req.Header.Set(header.Name, header.Value)
	}
	resp, err := e.streamClient.Do(req)
	if err != nil {
		return nil, sanitizedTransportError(parsed, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_ = resp.Body.Close()
		return nil, &statusError{host: parsed.Hostname(), code: resp.StatusCode}
	}
	return resp.Body, nil
}
