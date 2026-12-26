package encderiv

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/libencrypt"
)

const (
	// StageSuffix names a job's encrypted staging file inside its directory.
	StageSuffix = ".stage"
	// DefaultTTL bounds a token's whole life when a caller names no kind of
	// its own. Every caller should pass the TTL of its kind (below): a token
	// that outlives its work is a longer window for a leaked URL.
	DefaultTTL = 12 * time.Hour
	// Per-kind token lifetimes. Each bounds the slowest honest run of its
	// kind, not the typical one.
	//
	// SubtitleTTL covers one in-memory subtitle extraction.
	SubtitleTTL = 30 * time.Minute
	// AssetTTL covers one in-memory asset capture (a poster frame, a trickplay
	// sheet).
	AssetTTL = time.Hour
	// PrecomputeTTL covers one background HLS rendition precompute.
	PrecomputeTTL = 8 * time.Hour
	// LiveTTL covers one live encoder run.
	LiveTTL = 8 * time.Hour
	// OfflinePackTTL covers one offline-pack item transcode.
	OfflinePackTTL = 12 * time.Hour
	// DefaultIdleTimeout ends a token nobody has used for this long.
	DefaultIdleTimeout = 60 * time.Second
	// DefaultPollInterval is how often a running job re-checks authorization.
	DefaultPollInterval = time.Second
)

var (
	// ErrRevoked is returned when authorization ends before the job does: the
	// Library sealed, the Profile lost access, or the Media left its scope.
	ErrRevoked = errors.New("encderiv: authorization revoked")
	// ErrExpired is returned when the token outlives its TTL or idle timeout.
	ErrExpired = errors.New("encderiv: token expired")
	// ErrSourceDuration is returned when the duration probe cannot name a
	// positive playback length for the source, so the output's completeness
	// cannot be checked.
	ErrSourceDuration = errors.New("encderiv: source duration is unknown")
)

// Input is what the transcoder is handed. URL and Secret carry the bearer
// token: never log them. Port is the loopback port its sandbox must allow.
type Input struct {
	URL    string
	Secret string
	Port   int
}

// Job describes one derivative build.
type Job struct {
	// Open returns a fresh plaintext view of the source; the endpoint opens one
	// per request.
	Open Opener
	// Size is the plaintext length the endpoint serves.
	Size int64
	// StageDir is the server-owned directory that holds the staging file;
	// StageName is its single-component base name.
	StageDir  string
	StageName string
	// MaxBytes bounds the derivative's final length. Zero means unbounded.
	MaxBytes int64
	// ProbeDuration measures the source's playback length from the bytes the
	// endpoint serves at in, before the transcoder starts. The derivative's
	// reference track must run within the larger of one second and 1% of it:
	// a transcoder that stops early on a decoder error it does not report
	// still exits 0.
	// It must stop when ctx ends.
	ProbeDuration func(ctx context.Context, in Input) (time.Duration, error)
	// ExpectedDuration names how much of the probed source the derivative must
	// cover, for a derivative of part of it. Nil means the whole source. A
	// result that is not positive and no longer than the source fails the job.
	ExpectedDuration func(source time.Duration) time.Duration
	// TTL, IdleTimeout and PollInterval default to the package defaults.
	TTL          time.Duration
	IdleTimeout  time.Duration
	PollInterval time.Duration
	// SkipVerifyStage omits the extra decrypting pass that proves the staging
	// file still matches the bytes hashed as they streamed. A caller that
	// never reads Result.SHA256 (it only consumes Open, which authenticates
	// every chunk and the exact length as it reads) saves one full read of the
	// staging file. SHA256 then returns nil.
	SkipVerifyStage bool
	// Revoked reports a non-nil error once the job is no longer authorized.
	// It is checked before the job starts, throughout, and once more at the
	// end; any error revokes.
	Revoked func(context.Context) error
	// Transcode runs the transcoder against in and writes its fragmented MP4
	// to stdout. It must stop when ctx ends.
	Transcode func(ctx context.Context, in Input, stdout io.Writer) error

	now  func() time.Time
	peer peerChecker
}

func (j *Job) normalize() error {
	switch {
	case j.Open == nil || j.ProbeDuration == nil || j.Transcode == nil || j.Revoked == nil:
		return errors.New("encderiv: job is missing its source, duration probe, transcoder or revocation check")
	case j.Size < 0:
		return errors.New("encderiv: negative source size")
	case j.StageDir == "" || !filepath.IsAbs(j.StageDir):
		return errors.New("encderiv: staging directory must be absolute")
	case j.StageName == "" || j.StageName != filepath.Base(j.StageName) || strings.HasPrefix(j.StageName, "."):
		return errors.New("encderiv: staging name must be a single path component")
	case j.MaxBytes < 0:
		return errors.New("encderiv: negative size limit")
	}
	if j.TTL <= 0 {
		j.TTL = DefaultTTL
	}
	if j.IdleTimeout <= 0 {
		j.IdleTimeout = DefaultIdleTimeout
	}
	if j.PollInterval <= 0 {
		j.PollInterval = DefaultPollInterval
	}
	if j.now == nil {
		j.now = time.Now
	}
	if j.peer == nil {
		j.peer = defaultPeer
	}
	return nil
}

// StageSize is the length on disk of the staging file that holds plaintext
// bytes of transcoder output.
func StageSize(plaintext uint64) uint64 { return libencrypt.StreamSize(plaintext) }

// StagePlaintext is the transcoder output held by a staging file of stored
// bytes.
func StagePlaintext(stored uint64) uint64 { return libencrypt.StreamPlaintextSize(stored) }

// Result is a finished derivative held encrypted under its job's key in a
// staging file. Close removes the file and zeroes the key.
type Result struct {
	mu       sync.Mutex
	closed   bool
	path     string
	key      []byte
	insertAt int64
	index    []byte
	size     int64
	sha      [sha256.Size]byte
	// hashed is false when the job skipped the verification pass, so sha was
	// never computed.
	hashed bool
}

// Size is the final layout's length in bytes.
func (r *Result) Size() int64 { return r.size }

// SHA256 is the final layout's digest, or nil when the job set
// SkipVerifyStage and so never computed it.
func (r *Result) SHA256() []byte {
	if !r.hashed {
		return nil
	}
	return append([]byte(nil), r.sha[:]...)
}

// Open returns the final layout: the stream with its segment index placed
// before the first fragment. The reader fails if the staging file no longer
// decrypts to exactly Size bytes.
func (r *Result) Open() (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errors.New("encderiv: result is closed")
	}
	return openFinal(r.path, r.key, r.insertAt, r.index, r.size)
}

// Close removes the staging file and zeroes the key. It is idempotent.
func (r *Result) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	libencrypt.ZeroKey(r.key)
	if err := os.Remove(r.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("encderiv: remove staging: %w", err)
	}
	return nil
}

// Run builds one derivative. On any failure, including cancellation and
// revocation, no staging file remains and the key is zeroed.
func Run(ctx context.Context, job Job) (*Result, error) {
	if err := job.normalize(); err != nil {
		return nil, err
	}
	if err := job.Revoked(ctx); err != nil {
		return nil, ErrRevoked
	}
	key, err := libencrypt.NewRandomKey()
	if err != nil {
		return nil, fmt.Errorf("encderiv: staging key: %w", err)
	}
	path := filepath.Join(job.StageDir, job.StageName+StageSuffix)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // server-owned directory and validated single-component name
	if err != nil {
		libencrypt.ZeroKey(key)
		return nil, fmt.Errorf("encderiv: create staging: %w", err)
	}
	result, secret, err := run(ctx, &job, file, path, key)
	if err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		libencrypt.ZeroKey(key)
		return nil, redact(err, secret)
	}
	return result, nil
}

func run(parent context.Context, job *Job, file *os.File, path string, key []byte) (*Result, string, error) {
	sess, err := startSession(parent, sessionConfig{
		open:    job.Open,
		size:    job.Size,
		ttl:     job.TTL,
		idle:    job.IdleTimeout,
		poll:    job.PollInterval,
		revoked: job.Revoked,
		now:     job.now,
		peer:    job.peer,
	})
	if err != nil {
		return nil, "", err
	}
	defer sess.close()
	secret := sess.ep.token

	source, err := probeSource(sess, job)
	if err != nil {
		return nil, secret, err
	}
	expected, err := expectedDuration(job, source)
	if err != nil {
		return nil, secret, err
	}
	scan, transcodeErr, err := transcodeToStage(sess, job, file, key)
	sess.ep.Revoke()
	if failure := firstFailure(sess.ctx, sess.ep, err, transcodeErr); failure != nil {
		return nil, secret, failure
	}
	if err := file.Close(); err != nil {
		return nil, secret, fmt.Errorf("encderiv: close staging: %w", err)
	}
	index, err := scan.sidx()
	if err != nil {
		return nil, secret, err
	}
	if err := coversSource(scan.duration(), expected); err != nil {
		return nil, secret, err
	}
	finalLen := scan.n + int64(len(index))
	if job.MaxBytes > 0 && finalLen > job.MaxBytes {
		return nil, secret, ErrTooLarge
	}
	var sum [sha256.Size]byte
	if !job.SkipVerifyStage {
		var body [sha256.Size]byte
		copy(body[:], scan.sum.Sum(nil))
		if sum, err = verifyStage(path, key, scan.insertAt, index, scan.n, body); err != nil {
			return nil, secret, err
		}
	}
	if err := job.Revoked(parent); err != nil {
		return nil, secret, ErrRevoked
	}
	return &Result{path: path, key: key, insertAt: scan.insertAt, index: index, size: finalLen, sha: sum, hashed: !job.SkipVerifyStage}, secret, nil
}

// probeSource measures the source through the job's own endpoint, so the
// length the output is checked against is that of the bytes the transcoder
// reads. A revocation, endpoint failure or cancellation during the probe wins
// over the probe's own error.
func probeSource(sess *session, job *Job) (time.Duration, error) {
	source, err := job.ProbeDuration(sess.ctx, sess.input())
	if failure := firstFailure(sess.ctx, sess.ep, nil, nil); failure != nil {
		return 0, failure
	}
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrSourceDuration, err)
	}
	if source <= 0 {
		return 0, ErrSourceDuration
	}
	return source, nil
}

// expectedDuration is the length the derivative must cover: the whole probed
// source unless the job names a part of it.
func expectedDuration(job *Job, source time.Duration) (time.Duration, error) {
	if job.ExpectedDuration == nil {
		return source, nil
	}
	expected := job.ExpectedDuration(source)
	if expected <= 0 || expected > source {
		return 0, fmt.Errorf("%w: expected %v of a %v source", ErrSourceDuration, expected, source)
	}
	return expected, nil
}

// coversSource refuses a derivative that runs shorter than its source by more
// than one second or 1%, whichever is larger: room for encoders rounding the
// last frame, not for a transcode that stopped early.
func coversSource(output, source time.Duration) error {
	if output < source-max(time.Second, source/100) {
		return invalid("output runs %v of the source's %v", output.Round(time.Millisecond), source)
	}
	return nil
}

// transcodeToStage runs the transcoder and encrypts its output into the
// staging file as it arrives. It returns once the transcoder has exited.
func transcodeToStage(sess *session, job *Job, file *os.File, key []byte) (*fragmentReader, error, error) {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := job.Transcode(sess.ctx, sess.input(), pw)
		_ = pw.CloseWithError(err)
		done <- err
	}()
	scan := newFragmentReader(sess.ctx, pr, job.MaxBytes)
	err := libencrypt.EncryptStream(file, scan, key)
	if err != nil {
		sess.cancel(err)
		_ = pr.CloseWithError(err)
	}
	transcodeErr := <-done
	_ = pr.Close()
	return scan, transcodeErr, err
}

// firstFailure orders the reasons a job can fail so the most specific wins:
// revocation, then a failure the endpoint saw (a source that would not
// decrypt, a token used after it ended), then cancellation or expiry, then the
// output and the transcoder's own errors.
func firstFailure(ctx context.Context, ep *endpoint, encryptErr, transcodeErr error) error {
	cause := context.Cause(ctx)
	if errors.Is(cause, ErrRevoked) {
		return ErrRevoked
	}
	if err := ep.Err(); err != nil {
		return err
	}
	if ctx.Err() != nil && !errors.Is(cause, encryptErr) {
		return cause
	}
	if encryptErr != nil {
		return encryptErr
	}
	if transcodeErr != nil {
		return fmt.Errorf("encderiv: transcode: %w", transcodeErr)
	}
	return nil
}

// verifyStage decrypts the staging file once in its final layout, proving it
// still matches the bytes that were hashed as they streamed, and returns the
// final layout's digest.
func verifyStage(path string, key []byte, insertAt int64, index []byte, bodyLen int64, bodySum [sha256.Size]byte) ([sha256.Size]byte, error) {
	var none [sha256.Size]byte
	verifyStageHook()
	reader, err := openFinal(path, key, insertAt, index, bodyLen+int64(len(index)))
	if err != nil {
		return none, err
	}
	defer func() { _ = reader.Close() }()
	final := sha256.New()
	body := sha256.New()
	tee := &splitHasher{final: final, body: body, insertAt: insertAt, indexLen: int64(len(index))}
	if _, err := io.Copy(tee, reader); err != nil {
		return none, err
	}
	if !bytes.Equal(body.Sum(nil), bodySum[:]) {
		return none, errStageMismatch
	}
	var sum [sha256.Size]byte
	copy(sum[:], final.Sum(nil))
	return sum, nil
}

var errStageMismatch = errors.New("encderiv: staging file does not match the transcoder output")

// verifyStageHook is called as each verification pass starts. Tests use it to
// prove a job that sets SkipVerifyStage runs none.
var verifyStageHook = func() {}

// splitHasher hashes the final layout and, separately, the body without the
// index, so one pass proves both.
type splitHasher struct {
	final, body io.Writer
	insertAt    int64
	indexLen    int64
	pos         int64
}

func (s *splitHasher) Write(p []byte) (int, error) {
	_, _ = s.final.Write(p)
	for b := p; len(b) > 0; {
		switch {
		case s.pos < s.insertAt:
			n := min(int64(len(b)), s.insertAt-s.pos)
			_, _ = s.body.Write(b[:n])
			b, s.pos = b[n:], s.pos+n
		case s.pos < s.insertAt+s.indexLen:
			n := min(int64(len(b)), s.insertAt+s.indexLen-s.pos)
			b, s.pos = b[n:], s.pos+n
		default:
			_, _ = s.body.Write(b)
			s.pos += int64(len(b))
			b = nil
		}
	}
	return len(p), nil
}

// openFinal opens the staging file and returns its final layout, checked to be
// exactly size bytes long.
func openFinal(path string, key []byte, insertAt int64, index []byte, size int64) (io.ReadCloser, error) {
	file, err := os.Open(path) //nolint:gosec // the staging path this package created
	if err != nil {
		return nil, fmt.Errorf("encderiv: open staging: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("encderiv: stat staging: %w", err)
	}
	dr, err := libencrypt.NewDecryptReader(file, info.Size(), key)
	if err != nil {
		_ = file.Close()
		return nil, errStageMismatch
	}
	layout := io.MultiReader(io.LimitReader(dr, insertAt), bytes.NewReader(index), dr)
	return &exactReader{src: layout, remaining: size, closer: file}, nil
}

// exactReader yields exactly remaining bytes or fails.
type exactReader struct {
	src       io.Reader
	remaining int64
	closer    io.Closer
}

func (r *exactReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		var probe [1]byte
		if n, err := r.src.Read(probe[:]); n > 0 || (err != nil && !errors.Is(err, io.EOF)) {
			return 0, errStageMismatch
		}
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.src.Read(p)
	r.remaining -= int64(n)
	if errors.Is(err, io.EOF) {
		if r.remaining > 0 {
			return n, errStageMismatch
		}
		err = nil
	} else if err != nil {
		return n, errStageMismatch
	}
	return n, err
}

func (r *exactReader) Close() error { return r.closer.Close() }

// SweepStaging removes staging files a crashed or killed job left behind in
// the immediate subdirectories of root. Call it at startup, before any job.
func SweepStaging(root string) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("encderiv: sweep staging: %w", err)
	}
	var errs []error
	for _, dir := range entries {
		if !dir.IsDir() {
			continue
		}
		sub := filepath.Join(root, dir.Name())
		files, err := os.ReadDir(sub)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, file := range files {
			if !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), StageSuffix) {
				continue
			}
			if err := os.Remove(filepath.Join(sub, file.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("encderiv: sweep staging: %w", err)
	}
	return nil
}

// redactedError replaces the token in an error's message while still matching
// the sentinels the original wrapped.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string        { return e.msg }
func (e *redactedError) Is(target error) bool { return errors.Is(e.err, target) }

func redact(err error, secret string) error {
	if err == nil || secret == "" || !strings.Contains(err.Error(), secret) {
		return err
	}
	return &redactedError{msg: strings.ReplaceAll(err.Error(), secret, "[redacted]"), err: err}
}
