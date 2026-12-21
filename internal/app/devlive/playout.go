//go:build beamfall_dev_live && !beamfall_appstore

package devlive

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/scrape"
)

// One engine serves every stream, so its connection pool stays bounded.
var sharedEngine = sync.OnceValue(func() *scrape.Engine { return scrape.New() })

// A viewer that stops reading for this long frees its slot.
var writeStall = 15 * time.Second

// Stream advances at programme boundaries even when an encoder finishes early.
func (s station) stream(ctx context.Context, out io.Writer) error {
	engine := sharedEngine()
	started := time.Now()
	for ctx.Err() == nil {
		now := time.Now()
		current, start, end := s.airing(now)
		segment, cancel := context.WithDeadline(ctx, end)
		err := playProgramme(segment, engine, out, current, now.Sub(start), now.Sub(started))
		cancel()
		if err != nil && time.Now().Before(end) {
			return fmt.Errorf("play %s: %w", current.title, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Until(end)):
		}
	}
	return ctx.Err()
}

// Leave the response uncommitted until FFmpeg produces the first bytes.
type streamWriter struct {
	w       http.ResponseWriter
	started bool
}

func (out *streamWriter) Write(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	// Rolling deadline: a stalled reader fails the write instead of holding
	// one of the four slots forever. Recorders in tests do not support it.
	err := http.NewResponseController(out.w).SetWriteDeadline(time.Now().Add(writeStall))
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		return 0, err
	}
	if out.started {
		return out.w.Write(data)
	}
	out.w.Header().Set("Content-Type", "video/mp2t")
	out.started = true
	n, err := out.w.Write(data)
	if err == nil {
		err = http.NewResponseController(out.w).Flush()
	}
	return n, err
}

// readLimit bounds how long the helper reads one request. It does not limit
// a stream: net/http ignores the deadline on its background read.
var readLimit = 10 * time.Second

// Server is the helper's HTTP server. The write limit bounds error responses
// to a client that stops reading; streamWriter moves the deadline on before
// each stream write, so it never ends a stream that is being read. The read limit closes connections that
// stall mid-request on paths that never reach Handler, such as an unsupported
// Expect header; with the general OPTIONS handler off, OPTIONS * reaches
// Handler's body refusal.
func Server() *http.Server {
	return &http.Server{
		Handler:                      Handler(),
		ReadHeaderTimeout:            5 * time.Second,
		ReadTimeout:                  readLimit,
		WriteTimeout:                 writeStall,
		IdleTimeout:                  15 * time.Second,
		DisableGeneralOptionsHandler: true,
	}
}

// refuseBody answers 400 and closes the connection at once. Returning from
// the handler would let net/http wait, unbounded, to drain an unsent body.
func refuseBody(w http.ResponseWriter) {
	conn, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(writeStall))
	_, _ = buf.WriteString("HTTP/1.1 400 Bad Request\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
	_ = buf.Flush()
}

// Handler serves only the fixed station keys over the private socket.
func Handler() http.Handler {
	mux := http.NewServeMux()
	slots := make(chan struct{}, 4)
	for _, s := range stations {
		mux.HandleFunc("GET /feed/"+s.key, func(w http.ResponseWriter, r *http.Request) {
			// ServeMux also routes HEAD here, and HEAD discards writes, so the
			// stall deadline could never free its slot.
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			out := &streamWriter{w: w}
			if err := s.stream(r.Context(), out); err != nil && r.Context().Err() == nil {
				slog.Warn("development playout failed", "station", s.key, "error", err)
				if !out.started {
					http.Error(w, "station unavailable", http.StatusBadGateway)
				}
			}
		})
	}
	// No route takes a body. Refuse one on every method and path, before
	// routing, so neither a slot nor a connection waits on it.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != 0 || len(r.TransferEncoding) > 0 {
			refuseBody(w)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// Keep FFmpeg's input local. Core checks the public source and each redirect
// and serves just the requested byte ranges. Nothing is saved to the library.
func previewRanges(engine *scrape.Engine, source string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, err := engine.OpenOriginRange(r.Context(), source, r.Header.Get("Range"))
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "video/mp4")
		if resp.AcceptRanges != "" {
			w.Header().Set("Accept-Ranges", resp.AcceptRanges)
		}
		if resp.ContentRange != "" {
			w.Header().Set("Content-Range", resp.ContentRange)
		}
		if resp.StatusCode == http.StatusOK && resp.TotalSize > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(resp.TotalSize, 10))
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}
}

func playProgramme(ctx context.Context, engine *scrape.Engine, out io.Writer, item programme, seek, offset time.Duration) error {
	path := "/" + rand.Text() + ".mp4"
	mux := http.NewServeMux()
	mux.Handle("GET "+path, previewRanges(engine, item.url))
	// Bind explicitly: httptest panics on a failed bind, which would take
	// down the whole server from a local tune's goroutine.
	listener, err := listenLoopback()
	if err != nil {
		return fmt.Errorf("programme input: %w", err)
	}
	input := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = input.Serve(listener) }()
	defer input.Close()
	remaining := time.Duration(item.seconds)*time.Second - seek
	return encode(ctx, "http://"+listener.Addr().String()+path, out, seek, offset, remaining)
}

// listenLoopback binds the per-programme input server.
var listenLoopback = func() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }

// encode writes one programme as MPEG-TS from a loopback input URL.
// tailMargin is three 1024-sample AAC frames at 48 kHz. Each programme's
// encoder adds a priming frame before its start and pads its last frame, and
// the muxer shifts both tracks to cover the priming, so both tracks end this
// much early to keep timestamps rising into the next programme.
const tailMargin = 3 * 1024 * time.Second / 48000

// errUnsafeEncodeInput refuses FFmpeg input that playProgramme would not generate.
var errUnsafeEncodeInput = errors.New("devlive: refusing unsafe encoder input")

// inputPath is the per-programme path playProgramme serves: a random token and ".mp4".
var inputPath = regexp.MustCompile(`^/[A-Za-z0-9]+\.mp4$`)

// checkEncodeInput keeps FFmpeg's argv to what playProgramme generates. exec runs
// FFmpeg without a shell, so this guards argument injection: the input must be
// http://<loopback IP>:<port>/<token>.mp4 exactly (so it can never start with "-"),
// and the clock values must not be negative.
func checkEncodeInput(inputURL string, seek, offset time.Duration) error {
	if seek < 0 || offset < 0 {
		return fmt.Errorf("%w: negative seek or offset", errUnsafeEncodeInput)
	}
	u, err := url.Parse(inputURL)
	if err != nil || u.Scheme != "http" || !inputPath.MatchString(u.Path) ||
		inputURL != "http://"+u.Host+u.Path {
		return fmt.Errorf("%w: input is not a loopback programme URL", errUnsafeEncodeInput)
	}
	host, port, err := net.SplitHostPort(u.Host)
	ip := net.ParseIP(host)
	if n, perr := strconv.ParseUint(port, 10, 16); err != nil || perr != nil || n == 0 || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%w: input is not on a loopback address", errUnsafeEncodeInput)
	}
	return nil
}

func encode(ctx context.Context, inputURL string, out io.Writer, seek, offset, remaining time.Duration) error {
	if err := checkEncodeInput(inputURL, seek, offset); err != nil {
		return err
	}
	seconds := func(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', 3, 64) }
	end := seconds(max(remaining-tailMargin, time.Millisecond))
	// Match codecs, geometry and time base across programme changes. Seek
	// before decoding and pace output so the guide and playout share a clock.
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error", // #nosec G204 -- no shell; fixed argv, checkEncodeInput admits only a loopback URL and non-negative typed durations.
		"-protocol_whitelist", "http,tcp", "-rw_timeout", "12000000", "-f", "mov",
		"-ss", seconds(seek), "-re", "-readrate_initial_burst", "6", "-i", inputURL,
		"-map", "0:v:0", "-map", "0:a:0?", "-vf", "scale=854:480:force_original_aspect_ratio=decrease:force_divisible_by=2,pad=854:480:(ow-iw)/2:(oh-ih)/2,setsar=1,fps=25,trim=end="+end,
		"-c:v", "libx264", "-threads", "2", "-preset", "veryfast", "-tune", "zerolatency", "-pix_fmt", "yuv420p", "-g", "50", "-sc_threshold", "0",
		"-af", "atrim=end="+end, "-c:a", "aac", "-ar", "48000", "-ac", "2", "-output_ts_offset", seconds(offset), "-muxdelay", "0", "-f", "mpegts", "pipe:1")
	// The encoder has no need for the server process environment.
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Stdout = out
	diag := &tailBuffer{}
	cmd.Stderr = diag
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if msg := diag.String(); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

// tailBuffer keeps the last bytes of FFmpeg's error output for diagnostics.
type tailBuffer struct{ data []byte }

const tailLimit = 1024

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	if len(b.data) > tailLimit {
		b.data = b.data[len(b.data)-tailLimit:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	return strings.Join(strings.Fields(strings.ToValidUTF8(string(b.data), "")), " ")
}
