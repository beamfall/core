package main

import (
	"context"
	"io"
	"testing"
	"time"
)

type observedEventPipe struct {
	*io.PipeWriter
	blocked chan struct{}
}

func (p observedEventPipe) Write(b []byte) (int, error) {
	if len(b) == 1 && b[0] == 'H' {
		close(p.blocked)
	}
	return p.PipeWriter.Write(b)
}

func TestPrivateNativeEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	blocked := make(chan struct{})
	report, stopped := sendNativeEvents(ctx, observedEventPipe{w, blocked})
	report('S')
	report('F')
	var codes [2]byte
	if _, err := io.ReadFull(r, codes[:]); err != nil || string(codes[:]) != "SF" {
		t.Fatalf("%q %v", codes, err)
	}
	// No further reads. Prove the sender entered Write before flooding or cancelling it.
	report('H')
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("unread write never started")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 10000 {
			report('S')
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("blocked scan on slow host")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("writer stuck on unread pipe")
	}
}
