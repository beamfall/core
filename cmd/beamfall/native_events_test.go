package main

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestPrivateNativeEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	report, stopped := sendNativeEvents(ctx, w)
	report('S')
	report('F')
	var codes [2]byte
	if _, err := io.ReadFull(r, codes[:]); err != nil || string(codes[:]) != "SF" {
		t.Fatalf("%q %v", codes, err)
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
