package nodehostd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/hashicorp/yamux"
)

const (
	blockSize  = 256 << 10
	MaxEntries = 4096
)

var (
	ErrOffline  = errors.New("origin unavailable")
	fingerprint = regexp.MustCompile("^[a-f0-9]{64}$")
	format      = regexp.MustCompile("^[a-zA-Z0-9_.-]{1,32}$")
)

// Item deliberately has no path, library selector or playback credential.
type Item struct {
	Blocks                                            []byte `json:"-"`
	Digest, Title, Container, Codec, Class, Extension string
	Size                                              int64
	Duration, Width, Height                           int
}

// MediaExtension accepts only the formats supported by the read-only node.
func MediaExtension(ext string) bool {
	switch ext {
	case "mp3", "flac", "m4a", "m4b", "aac", "wav", "opus", "ogg", "mp4", "mov", "m4v", "mkv", "webm", "avi":
		return true
	}
	return false
}

func (m Item) Valid() bool {
	return fingerprint.MatchString(m.Digest) &&
		m.Size > 0 && m.Size <= 1<<44 && m.Duration > 0 && m.Duration <= 31*86400 &&
		m.Width >= 0 && m.Width <= 32768 && m.Height >= 0 && m.Height <= 32768 &&
		(m.Class == "audio" || m.Class == "video") && format.MatchString(m.Container) &&
		format.MatchString(m.Codec) && MediaExtension(m.Extension) &&
		len(m.Title) <= 512 && strings.TrimSpace(m.Title) != "" && strings.IndexFunc(m.Title, unicode.IsControl) < 0
}

type Hub struct {
	// Authorize checks operator policy and the authenticated peer leaf.
	Authorize func(*x509.Certificate, string) (string, error)
	Import    func(context.Context, string, []Item) error
	mu        sync.Mutex
	peers     map[string]*peer
	global    chan struct{}
}

type peer struct {
	session *yamux.Session
	slots   chan struct{}
	current func() bool
	items   map[string]Item
}

type message struct {
	Type   string
	Count  int
	ID     string
	Offset int64
	Length int
}

func muxConfig() *yamux.Config {
	c := yamux.DefaultConfig()
	c.LogOutput = io.Discard
	c.ConnectionWriteTimeout = 10 * time.Second
	c.StreamOpenTimeout = 10 * time.Second
	c.KeepAliveInterval = 30 * time.Second
	return c
}

func (h *Hub) serve(conn *tls.Conn, leaf *x509.Certificate, build string) {
	id, err := h.Authorize(leaf, build)
	if err != nil || id == "" {
		return
	}
	if writeFrame(conn, message{Type: "node-status", ID: id}) != nil {
		return
	}
	var header message
	if readFrame(conn, &header) != nil || header.Type != "index-push" || header.Count < 0 || header.Count > MaxEntries {
		return
	}
	h.mu.Lock()
	if h.peers == nil {
		h.peers = make(map[string]*peer)
		h.global = make(chan struct{}, 32)
	}
	if h.peers[id] != nil {
		h.mu.Unlock()
		return
	}
	p := &peer{slots: make(chan struct{}, 4), items: make(map[string]Item)}
	h.peers[id] = p
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.peers, id); h.mu.Unlock() }()
	p.current = func() bool { now, err := h.Authorize(leaf, build); return err == nil && id == now }
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	budget := int64(MaxIndexBytes)
	batch := make([]Item, 0, header.Count)
	for i := 0; i < header.Count; i++ {
		var m Item
		if readFrame(conn, &m) != nil || !m.Valid() {
			return
		}
		if _, duplicate := p.items[m.Digest]; duplicate {
			return
		}
		budget -= m.commitmentSize()
		if budget < 0 {
			return
		}
		m.Blocks = make([]byte, m.commitmentSize())
		if _, err := io.ReadFull(conn, m.Blocks); err != nil || m.commitment() != m.Digest {
			return
		}
		p.items[m.Digest] = m
		batch = append(batch, m)
	}
	if !p.current() || h.Import(ctx, id, batch) != nil {
		return
	}
	if writeFrame(conn, message{Type: "index-push", Count: len(p.items)}) != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	session, err := yamux.Server(conn, muxConfig())
	if err != nil {
		return
	}
	defer session.Close()
	h.mu.Lock()
	p.session = session
	h.mu.Unlock()
	timer := time.NewTicker(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-session.CloseChan():
			return
		case <-timer.C:
			if !p.current() {
				return
			}
		}
	}
}

// Source is bound to the Mac's approved root. Unrecognized digests must fail closed.
type Source func(context.Context, string, int64, []byte) error

func Attach(ctx context.Context, cfg DialConfig, build string, items []Item, read Source, ready func()) error {
	if len(items) > MaxEntries {
		return errors.New("origin index too large")
	}
	conn, err := dial(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	if err = writeFrame(conn, openSessionRequest{Type: "node-enroll", Version: protoVersion, Revision: int(contractRevision), NodeID: build}); err != nil {
		return err
	}
	var reply message
	if err = readFrame(conn, &reply); err != nil || reply.Type != "node-status" || reply.ID == "" {
		return errors.New("main refused enrollment")
	}
	if err = writeFrame(conn, message{Type: "index-push", Count: len(items)}); err != nil {
		return err
	}
	for _, m := range items {
		if !m.Valid() || int64(len(m.Blocks)) != m.commitmentSize() || m.commitment() != m.Digest {
			return errors.New("invalid origin media")
		}
		if err = writeFrame(conn, m); err != nil {
			return err
		}
		if _, err = conn.Write(m.Blocks); err != nil {
			return err
		}
	}
	if err = readFrame(conn, &reply); err != nil || reply.Type != "index-push" || reply.Count != len(items) {
		return errors.New("main refused index")
	}
	_ = conn.SetDeadline(time.Time{})
	session, err := yamux.Client(conn, muxConfig())
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	defer session.Close()
	if ready != nil {
		ready()
	}
	slots := make(chan struct{}, 4)
	for {
		stream, err := session.Accept()
		if err != nil {
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = stream.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			defer stream.Close()
			serveStream(ctx, stream, read)
		}()
	}
}

func serveStream(ctx context.Context, stream net.Conn, read Source) {
	for {
		_ = stream.SetDeadline(time.Now().Add(30 * time.Second))
		var req message
		if readFrame(stream, &req) != nil || req.Type != "proxy-byte-range" || !fingerprint.MatchString(req.ID) || req.Length <= 0 || req.Length > blockSize || req.Offset < 0 {
			return
		}
		b := make([]byte, req.Length)
		if read(ctx, req.ID, req.Offset, b) != nil {
			return
		}
		if writeFrame(stream, req) != nil {
			return
		}
		if _, err := stream.Write(b); err != nil {
			return
		}
	}
}

type remoteFile struct {
	block []byte
	base  int64
	net.Conn
	ctx     context.Context
	release func()
	m       Item
	at      int64
	check   func() bool
}

func (f *remoteFile) Close() error { f.release(); return f.Conn.Close() }
func (f *remoteFile) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		off += f.at
	case io.SeekEnd:
		off += f.m.Size
	default:
		return 0, ErrOffline
	}
	if off < 0 || off > f.m.Size {
		return 0, ErrOffline
	}
	f.at = off
	return off, nil
}
func (f *remoteFile) Read(b []byte) (int, error) {
	if f.ctx.Err() != nil {
		return 0, f.ctx.Err()
	}
	if f.at == f.m.Size {
		return 0, io.EOF
	}
	if len(b) == 0 {
		return 0, nil
	}
	if !f.check() {
		return 0, ErrOffline
	}
	base := f.at / blockSize * blockSize
	if f.block == nil || f.base != base {
		length := min(blockSize, int(f.m.Size-base))
		req := message{Type: "proxy-byte-range", ID: f.m.Digest, Offset: base, Length: length}
		_ = f.SetDeadline(time.Now().Add(10 * time.Second))
		if err := writeFrame(f.Conn, req); err != nil {
			return 0, err
		}
		var reply message
		if readFrame(f.Conn, &reply) != nil || reply != req {
			return 0, ErrOffline
		}
		data := make([]byte, length)
		if _, err := io.ReadFull(f.Conn, data); err != nil {
			return 0, err
		}
		sum := sha256.Sum256(data)
		hashOffset := base / blockSize * sha256.Size
		if !bytes.Equal(sum[:], f.m.Blocks[hashOffset:hashOffset+sha256.Size]) || !f.check() {
			return 0, ErrOffline
		}
		f.block = data
		f.base = base
	}
	n := copy(b, f.block[f.at-base:])
	f.at += int64(n)
	return n, nil
}

func (h *Hub) Open(ctx context.Context, id, digest string, size int64, check func() bool) (io.ReadSeekCloser, error) {
	h.mu.Lock()
	p := h.peers[id]
	if p == nil || p.session == nil {
		h.mu.Unlock()
		return nil, ErrOffline
	}
	h.mu.Unlock()
	m, ok := p.items[digest]
	if !ok || m.Size != size || !p.current() {
		return nil, ErrOffline
	}
	select {
	case p.slots <- struct{}{}:
	default:
		return nil, ErrOffline
	}
	select {
	case h.global <- struct{}{}:
	default:
		<-p.slots
		return nil, ErrOffline
	}
	release := sync.OnceFunc(func() { <-p.slots; <-h.global })
	conn, err := p.session.Open()
	if err != nil {
		release()
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	f := &remoteFile{Conn: conn, ctx: ctx, m: m, check: func() bool { return !p.session.IsClosed() && p.current() && check() && !p.session.IsClosed() }, release: func() { stop(); release() }}
	return f, nil
}
