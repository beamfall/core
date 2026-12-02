package libencrypt

import (
	"context"
	"io"
	"os"
)

type ciphertextInput struct {
	reader io.ReaderAt
	closer io.Closer
	size   int64
}

func openCiphertext(path string) (ciphertextInput, error) {
	file, err := os.Open(path) //nolint:gosec // path selected by the internal caller
	if err != nil {
		return ciphertextInput{}, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return ciphertextInput{}, err
	}
	return ciphertextInput{reader: file, closer: file, size: info.Size()}, nil
}

type ciphertextRead struct {
	data   []byte
	offset int64
}

type ciphertextReadResult struct {
	n   int
	err error
}

type cancellableCiphertext struct {
	ctx     context.Context
	cancel  context.CancelFunc
	reads   chan ciphertextRead
	results chan ciphertextReadResult
}

func openCancellableCiphertext(ctx context.Context, open func() (ciphertextInput, error)) (ciphertextInput, error) {
	ctx, cancel := context.WithCancel(ctx)
	reader := &cancellableCiphertext{
		ctx: ctx, cancel: cancel, reads: make(chan ciphertextRead), results: make(chan ciphertextReadResult),
	}
	type openResult struct {
		size int64
		err  error
	}
	opened := make(chan openResult)
	// A regular-file syscall can remain blocked after cancellation. Only the
	// ciphertext worker can outlive it; it owns the file and never gets the
	// Library lease, a key, or a buffer shared with the caller.
	go func() {
		if ctx.Err() != nil {
			return
		}
		input, err := open()
		if err == nil {
			defer input.closer.Close()
		}
		select {
		case opened <- openResult{size: input.size, err: err}:
		case <-ctx.Done():
			return
		}
		if err == nil {
			reader.serveReads(input.reader)
		}
	}()
	select {
	case result := <-opened:
		if result.err != nil {
			cancel()
			return ciphertextInput{}, result.err
		}
		return ciphertextInput{reader: reader, closer: reader, size: result.size}, nil
	case <-ctx.Done():
		cancel()
		return ciphertextInput{}, context.Cause(ctx)
	}
}

func (r *cancellableCiphertext) serveReads(src io.ReaderAt) {
	for {
		select {
		case <-r.ctx.Done():
			return
		case read := <-r.reads:
			n, err := src.ReadAt(read.data, read.offset)
			select {
			case <-r.ctx.Done():
				return
			case r.results <- ciphertextReadResult{n: n, err: err}:
			}
		}
	}
}

func (r *cancellableCiphertext) ReadAt(p []byte, offset int64) (int, error) {
	data := make([]byte, len(p))
	select {
	case <-r.ctx.Done():
		return 0, context.Cause(r.ctx)
	case r.reads <- ciphertextRead{data: data, offset: offset}:
	}
	select {
	case <-r.ctx.Done():
		return 0, context.Cause(r.ctx)
	case result := <-r.results:
		copy(p, data[:result.n])
		return result.n, result.err
	}
}

func (r *cancellableCiphertext) Close() error {
	r.cancel()
	return nil
}
