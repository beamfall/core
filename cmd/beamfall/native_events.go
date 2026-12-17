package main

import (
	"context"
	"io"
)

func sendNativeEvents(ctx context.Context, out io.WriteCloser) (func(byte), <-chan struct{}) {
	queue := make(chan byte, 8)
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = out.Close() })
	go func() {
		defer close(done)
		defer func() {
			if stop() {
				_ = out.Close()
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case code := <-queue:
				if _, err := out.Write([]byte{code}); err != nil {
					return
				}
			}
		}
	}()
	return func(code byte) {
		select {
		case <-done:
		case queue <- code:
		default:
		}
	}, done
}
