package nodehostd_test

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/nodehostd"
)

func TestOriginRangeIntegrity(t *testing.T) {
	main, pin := genSelfSigned(t)
	node, _ := genSelfSigned(t)
	svc, id := enrollNodeA(t, node, pin)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := nodehostd.NewServer(svc, nodehostd.ProductionPolicy(), mtlsConfig(main), nil)
	data := bytes.Repeat([]byte("origin"), 100000)
	item := nodehostd.Item{Streams: []nodehostd.Stream{{Type: "audio", Codec: "flac"}}, Size: int64(len(data)), Title: "Fixture", Duration: 20, Class: "audio", Extension: "flac", Container: "flac", Codec: "flac"}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err = item.Commit(ctx, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	tail := data[512<<10:]
	if !item.VerifyBlock(512<<10, tail) || item.VerifyBlock(512<<10, make([]byte, len(tail))) || item.VerifyBlock(1, tail) || item.VerifyBlock(0, tail) {
		t.Fatal("invalid origin block verification")
	}

	if !item.Valid() {
		t.Fatal("invalid fixture")
	}
	for _, invalid := range [][]nodehostd.Stream{nil, {{Type: "audio", Codec: "aac"}}, {item.Streams[0], item.Streams[0]}, {{Type: "audio", Codec: "flac", Language: "bad\n"}}} {
		bad := item
		bad.Streams = invalid
		if bad.Valid() {
			t.Fatal("invalid stream inventory accepted")
		}
	}
	for _, ext := range []string{"html", "xml", "svg", "js", "mp4.html", ""} {
		bad := item
		bad.Extension = ext
		if bad.Valid() {
			t.Fatalf("unexpected extension %q", ext)
		}
	}
	extra := item
	extra.Title = "Added"
	extraData := bytes.Repeat([]byte("second"), 100000)
	if err = extra.Commit(ctx, bytes.NewReader(extraData)); err != nil {
		t.Fatal(err)
	}
	if !extra.Valid() || extra.Digest == item.Digest {
		t.Fatal("invalid second fixture")
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var refreshed atomic.Bool
	var imported, revoked, corrupt, injected, denied atomic.Bool
	hub := &nodehostd.Hub{
		Authorize: func(leaf *x509.Certificate, build string) (string, error) {
			if revoked.Load() || build != "approved" || !bytes.Equal(leaf.Raw, node.Certificate[0]) {
				return "", nodehostd.ErrOffline
			}
			return id, nil
		},
		Import: func(_ context.Context, n, build string, items []nodehostd.Item) error {
			if build != "approved" {
				return nodehostd.ErrOffline
			}
			if n == id && len(items) == 2 && items[0].Digest == item.Digest && items[1].Digest == extra.Digest {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
				refreshed.Store(true)
				return nil
			}
			if n != id || len(items) != 1 || items[0].Digest != item.Digest {
				return nodehostd.ErrOffline
			}
			imported.Store(true)
			return nil
		},
	}
	srv.Origins = hub
	go srv.Serve(ln)
	defer srv.Shutdown()
	cfg := nodehostd.DialConfig{Addr: ln.Addr().String(), MainSPKIPin: pin, NodeCert: node}
	if nodehostd.Attach(ctx, cfg, "denied", []nodehostd.Item{item}, nil, nil) == nil || imported.Load() {
		t.Fatal("unapproved node accepted")
	}
	updates := make(chan []nodehostd.Item)
	result := make(chan error, 1)
	ready := make(chan struct{})
	done := make(chan error, 1)
	nodeCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	go func() {
		done <- nodehostd.AttachRefreshing(nodeCtx, cfg, "approved", []nodehostd.Item{item}, func(_ context.Context, key string, off int64, b []byte) error {
			if key == extra.Digest && off >= 0 && off+int64(len(b)) <= extra.Size {
				copy(b, extraData[off:])
				return nil
			}
			if key != item.Digest || off < 0 || off+int64(len(b)) > item.Size {
				return nodehostd.ErrOffline
			}
			copy(b, data[off:])
			if corrupt.Load() && off > 0 {
				injected.Store(true)
				b[0] ^= 1
			}
			return nil
		}, func() { close(ready) }, func(live context.Context, publish func([]nodehostd.Item) error) {
			for {
				select {
				case <-live.Done():
					return
				case batch := <-updates:
					result <- publish(batch)
				}
			}
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if !imported.Load() {
		t.Fatal("missing publication")
	}
	open := func() (io.ReadSeekCloser, error) {
		return hub.Open(ctx, id, item.Digest, item.Size, func() bool { return !denied.Load() })
	}
	// The hub acknowledges the index before it records the session, so ready can
	// fire just before the first Open works.
	var files []io.ReadSeekCloser
	for len(files) == 0 {
		f, err := open()
		if err == nil {
			defer f.Close()
			files = append(files, f)
		} else if !errors.Is(err, nodehostd.ErrOffline) || ctx.Err() != nil {
			t.Fatal(err)
		} else {
			time.Sleep(time.Millisecond)
		}
	}
	for len(files) < 3 {
		f, err := open()
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		files = append(files, f)
	}
	var b [32]byte
	if _, err = io.ReadFull(files[0], b[:]); err != nil || !bytes.Equal(b[:], data[:32]) {
		t.Fatal("initial read", err)
	}
	push := func(batch []nodehostd.Item) error {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case updates <- batch:
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case err := <-result:
			return err
		}
		return ctx.Err()
	}
	if err = push([]nodehostd.Item{item, item}); err == nil || refreshed.Load() {
		t.Fatal("duplicate accepted")
	}
	if _, err = files[0].Seek(300000, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(files[0], b[:]); err != nil || !bytes.Equal(b[:], data[300000:300032]) {
		t.Fatal("failed refresh interrupted stream", err)
	}
	select {
	case updates <- []nodehostd.Item{item, extra}:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err = files[0].Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(files[0], b[:]); err != nil || !bytes.Equal(b[:], data[:32]) {
		t.Fatal("refresh interrupted stream", err)
	}
	close(release)
	select {
	case err = <-result:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err != nil || !refreshed.Load() {
		t.Fatal("live refresh failed", err)
	}
	added, err := hub.Open(ctx, id, extra.Digest, extra.Size, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(added, b[:]); err != nil || !bytes.Equal(b[:], extraData[:32]) {
		t.Fatal("new file unavailable", err)
	}
	defer added.Close()
	if _, err = open(); err == nil {
		t.Fatal("capacity exceeded")
	}
	denied.Store(true)
	if n, err := files[0].Read(b[:]); n != 0 || err == nil {
		t.Fatal("cached bytes after grant loss")
	}
	denied.Store(false)
	corrupt.Store(true)
	if _, err = files[0].Seek(300000, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if n, err := files[0].Read(b[:]); !injected.Load() || n != 0 || err == nil {
		t.Fatal("substitution accepted")
	}
	if _, err = io.ReadFull(files[2], b[:]); err != nil {
		t.Fatal(err)
	}
	revoked.Store(true)
	if n, err := files[1].Read(b[:]); n != 0 || err == nil {
		t.Fatal("revocation ignored")
	}
	revoked.Store(false)
	_ = added.Close()
	disconnect()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("node did not stop")
	}

	for {
		if ctx.Err() != nil {
			t.Fatal("peer remained live")
		}
		f, e := open()
		if e != nil {
			break
		}
		_ = f.Close()
		time.Sleep(time.Millisecond)
	}
	// Open can fail a moment before the session reports closed. Cached bytes
	// must stop once it does; staying in the cached block keeps this about them.
	for {
		if _, err = files[2].Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		n, err := files[2].Read(b[:])
		if ctx.Err() != nil {
			t.Fatal("cached bytes after disconnect")
		}
		if err != nil {
			if n != 0 {
				t.Fatal("bytes returned with an error after disconnect")
			}
			break
		}
		time.Sleep(time.Millisecond)
	}
}
