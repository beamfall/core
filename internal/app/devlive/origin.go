//go:build beamfall_dev_live && !beamfall_appstore

package devlive

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/scrape"
)

const Socket = "/run/live/playout.sock"

// Only capabilities minted in this process can select the private transport.
// No provider URLs, credentials, ranges or redirects cross this boundary.
var Provider = lineup{origin: "https://" + rand.Text() + ".invalid"}

type localBody struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (b localBody) Close() error { b.cancel(); return b.PipeReader.Close() }

// Unstamped reports whether this binary is a development build. A release
// stamp wins over the build tag: tags can leak in through GOFLAGS, and the
// fixtures must never reach a stamped binary.
func Unstamped() bool {
	v := capabilities.ReleaseVersion
	return capabilities.ReleaseCommit == "" && (v == "development" || strings.HasPrefix(v, "development+"))
}

func Open(ctx context.Context, raw string) (scrape.OriginResponse, bool, error) {
	if !Unstamped() {
		return scrape.OriginResponse{}, false, nil
	}
	for _, s := range stations {
		if raw != Provider.origin+"/"+s.key {
			continue
		}
		// make dev-run has no container sidecar.
		if os.Getenv("BEAMFALL_DEV_LIVE_LOCAL") == "1" {
			child, cancel := context.WithCancel(ctx)
			reader, writer := io.Pipe()
			// Cancellation unblocks an encoder write the consumer never reads.
			context.AfterFunc(child, func() { _ = reader.CloseWithError(child.Err()) })
			go func() { _ = writer.CloseWithError(s.stream(child, writer)) }()
			return response(localBody{reader, cancel}), true, nil
		}
		return openSocket(ctx, s.key, Socket)
	}
	return scrape.OriginResponse{}, false, nil
}

func response(body io.ReadCloser) scrape.OriginResponse {
	return scrape.OriginResponse{Body: body, ContentType: "video/mp2t", StatusCode: 200, TotalSize: -1}
}

func openSocket(ctx context.Context, key, socket string) (scrape.OriginResponse, bool, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://fixture/feed/"+key, nil)
	if err != nil {
		return scrape.OriginResponse{}, true, err
	}
	transport := http.Transport{DisableKeepAlives: true, ResponseHeaderTimeout: 25 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dialer := net.Dialer{Timeout: 3 * time.Second}
			return dialer.DialContext(ctx, "unix", socket)
		}}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return scrape.OriginResponse{}, true, err
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "video/mp2t" {
		_ = resp.Body.Close()
		return scrape.OriginResponse{}, true, errors.New("dev stream unavailable")
	}
	return response(resp.Body), true, nil
}
