package tagwrite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// WriteTags gives a file this long, and more for a large one: a video is copied
// and read about six times.
const (
	tagWriteTime         = 30 * time.Second
	tagWriteBytesPerTime = 4 << 20 // for each further second
)

var errTooSlow = errors.New("tagwrite: the file took too long")

// withFileDeadline returns a context that ends when a file of size takes too long.
func withFileDeadline(ctx context.Context, size int64) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, tagWriteTime+time.Duration(size/tagWriteBytesPerTime)*time.Second, errTooSlow)
}

// refuseSlow marks the error of a file that took too long as refused, so that
// other files of the same batch can go on.
func refuseSlow(ctx context.Context, err error) error {
	if err != nil && errors.Is(context.Cause(ctx), errTooSlow) && !errors.Is(err, ErrMutationRefused) {
		return fmt.Errorf("%w: %w: %w", ErrMutationRefused, errTooSlow, err)
	}
	return err
}

// contextReader stops a long copy when ctx ends.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
