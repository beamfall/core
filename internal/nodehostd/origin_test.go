package nodehostd_test

import (
	"bytes"
	"context"
	"crypto/x509"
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
	item := nodehostd.Item{Size: int64(len(data)), Title: "Fixture", Duration: 20, Class: "audio", Extension: "flac", Container: "flac", Codec: "flac"}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err = item.Commit(ctx, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if !item.Valid() {
		t.Fatal("invalid fixture")
	}
	for _, ext := range []string{"html", "xml", "svg", "js", "mp4.html", ""} {
		bad := item
		bad.Extension = ext
		if bad.Valid() {
			t.Fatalf("unexpected extension %q", ext)
		}
	}
	var imported, revoked, corrupt, injected, denied atomic.Bool
	hub := &nodehostd.Hub{
		Authorize: func(leaf *x509.Certificate, build string) (string, error) {
			if revoked.Load() || build != "approved" || !bytes.Equal(leaf.Raw, node.Certificate[0]) {
				return "", nodehostd.ErrOffline
			}
			return id, nil
		},
		Import: func(_ context.Context, n string, items []nodehostd.Item) error {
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
	ready := make(chan struct{})
	done := make(chan error, 1)
	nodeCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	go func() {
		done <- nodehostd.Attach(nodeCtx, cfg, "approved", []nodehostd.Item{item}, func(_ context.Context, key string, off int64, b []byte) error {
			if key != item.Digest || off < 0 || off+int64(len(b)) > item.Size {
				return nodehostd.ErrOffline
			}
			copy(b, data[off:])
			if corrupt.Load() && off > 0 {
				injected.Store(true)
				b[0] ^= 1
			}
			return nil
		}, func() { close(ready) })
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
	var files []io.ReadSeekCloser
	for len(files) < 4 {
		f, err := open()
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		files = append(files, f)
	}
	if _, err = open(); err == nil {
		t.Fatal("capacity exceeded")
	}
	var b [32]byte
	if _, err = io.ReadFull(files[0], b[:]); err != nil || !bytes.Equal(b[:], data[:32]) {
		t.Fatal("initial read", err)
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
	if err := files[3].Close(); err != nil {
		t.Fatal(err)
	}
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
	if n, err := files[2].Read(b[:]); n != 0 || err == nil {
		t.Fatal("cached bytes after disconnect")
	}
}
