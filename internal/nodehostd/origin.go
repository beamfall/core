package nodehostd

import (
	"bytes"
	"context"
	"crypto/rand"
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

// Stream is the bounded technical inventory. It excludes file names and free-form tags.
type Stream struct {
	Index                 int
	Type                  string
	Codec                 string
	Profile               string
	Level                 int
	Language              string
	Default               bool
	Forced                bool
	HearingImpaired       bool
	VisualImpaired        bool
	Commentary            bool
	Channels              int
	ChannelLayout         string
	BitDepth              int
	ColorTransfer         string
	ColorPrimaries        string
	HDR10Plus             bool
	DoViProfile           int
	DoViBLCompatID        int
	SampleAspectRatio     string
	FieldOrder            string
	SampleRate            int
	EncoderDelaySamples   int
	EncoderPaddingSamples int
	DecodedSamples        int64
}

// IndexCost charges track data and block commitments against the same per-index cap.
func (m Item) IndexCost() int64 { return m.commitmentSize() + int64(len(m.Streams))*512 }

func (m Item) validStreams() bool {
	if len(m.Streams) == 0 || len(m.Streams) > 64 {
		return false
	}
	primary := false
	previous := -1
	for _, t := range m.Streams {
		if t.Index <= previous || t.Index > 65535 || !format.MatchString(t.Codec) || t.Channels < 0 || t.Channels > 128 || t.BitDepth < 0 || t.BitDepth > 128 || t.SampleRate < 0 || t.SampleRate > 1536000 || t.EncoderDelaySamples < 0 || t.EncoderPaddingSamples < 0 || t.DecodedSamples < 0 {
			return false
		}
		previous = t.Index
		switch t.Type {
		case "audio", "video", "subtitle":
		default:
			return false
		}
		for _, v := range []string{t.Profile, t.Language, t.ChannelLayout, t.ColorTransfer, t.ColorPrimaries, t.SampleAspectRatio, t.FieldOrder} {
			if len(v) > 128 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
				return false
			}
		}
		if t.Type == m.Class && t.Codec == m.Codec {
			primary = true
		}
	}
	return primary
}

// Item deliberately has no path, library selector or playback credential.
type Item struct {
	Streams                                           []Stream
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
	return m.validStreams() && fingerprint.MatchString(m.Digest) &&
		m.Size > 0 && m.Size <= 1<<44 && m.Duration > 0 && m.Duration <= 31*86400 &&
		m.Width >= 0 && m.Width <= 32768 && m.Height >= 0 && m.Height <= 32768 &&
		(m.Class == "audio" || m.Class == "video") && format.MatchString(m.Container) &&
		format.MatchString(m.Codec) && MediaExtension(m.Extension) &&
		len(m.Title) <= 512 && strings.TrimSpace(m.Title) != "" && strings.IndexFunc(m.Title, unicode.IsControl) < 0
}

type Hub struct {
	// Authorize checks operator policy and the authenticated peer leaf.
	Authorize func(*x509.Certificate, string) (string, error)
	Import    func(context.Context, string, string, []Item) error
	mu        sync.Mutex
	peers     map[string]*peer
	global    chan struct{}
}

type peer struct {
	build, committed string
	session          *yamux.Session
	slots            chan struct{}
	current          func() bool
	items            map[string]Item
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

func (h *Hub) serve(conn *tls.Conn, leaf *x509.Certificate, build string, onAdmitted func()) {
	id, err := h.Authorize(leaf, build)
	if err != nil || id == "" {
		return
	}
	if writeFrame(conn, message{Type: "node-status", ID: id}) != nil {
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
	p := &peer{build: build, slots: make(chan struct{}, 4), items: make(map[string]Item)}
	h.peers[id] = p
	h.mu.Unlock()
	if onAdmitted != nil {
		onAdmitted()
	}
	defer func() { h.mu.Lock(); delete(h.peers, id); h.mu.Unlock() }()
	p.current = func() bool { now, err := h.Authorize(leaf, build); return err == nil && id == now }
	if !h.receiveIndex(conn, id, p) {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	session, err := yamux.Server(conn, muxConfig())
	if err != nil {
		return
	}
	h.mu.Lock()
	p.session = session
	h.mu.Unlock()
	// The worker can publish another complete index on its own stream.
	// Serialize refreshes while existing byte readers stay attached.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			stream, err := session.Accept()
			if err != nil {
				return
			}
			h.receiveIndex(stream, id, p)
			_ = stream.Close()
		}
	}()
	defer func() { _ = session.Close(); <-done }()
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

func (h *Hub) receiveIndex(conn net.Conn, id string, p *peer) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	var header message
	if readFrame(conn, &header) != nil {
		return false
	}
	if header.Type == "index-status" && p.session != nil && p.current() {
		return writeFrame(conn, message{Type: "index-status", ID: p.committed}) == nil
	}
	if len(header.ID) > 64 || header.Type != "index-push" || header.Count < 0 || header.Count > MaxEntries {
		return false
	}
	next := make(map[string]Item, header.Count)
	budget := int64(MaxIndexBytes)
	batch := make([]Item, 0, header.Count)
	for i := 0; i < header.Count; i++ {
		var m Item
		if readFrame(conn, &m) != nil || !m.Valid() {
			return false
		}
		if _, duplicate := next[m.Digest]; duplicate {
			return false
		}
		budget -= m.IndexCost()
		if budget < 0 {
			return false
		}
		m.Blocks = make([]byte, m.commitmentSize())
		if _, err := io.ReadFull(conn, m.Blocks); err != nil || m.commitment() != m.Digest {
			return false
		}
		next[m.Digest] = m
		batch = append(batch, m)
	}
	if !p.current() || h.Import(ctx, id, p.build, batch) != nil {
		return false
	}
	h.mu.Lock()
	p.items = next
	p.committed = header.ID
	h.mu.Unlock()
	return writeFrame(conn, message{Type: "index-push", Count: len(next)}) == nil
}

// Source is bound to the Mac's approved root. Unrecognized digests must fail closed.
type Source func(context.Context, string, int64, []byte) error

func Attach(ctx context.Context, cfg DialConfig, build string, items []Item, read Source, ready func()) error {
	return AttachRefreshing(ctx, cfg, build, items, read, ready, nil)
}

// AttachRefreshing runs refresh until disconnect. Only one index is sent at a time.
func AttachRefreshing(ctx context.Context, cfg DialConfig, build string, items []Item, read Source, ready func(), refresh func(context.Context, func([]Item) error)) error {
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
	if err = pushIndex(conn, items, ""); err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Time{})
	session, err := yamux.Client(conn, muxConfig())
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	defer session.Close()
	live, cancel := context.WithCancel(ctx)
	defer cancel()
	if refresh != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			refresh(live, func(next []Item) error {
				stream, err := session.Open()
				if err != nil {
					return err
				}
				token := rand.Text()
				err = pushIndex(stream, next, token)
				_ = stream.Close()
				if err == nil {
					return nil
				}
				// The main processes these streams serially. A status reply
				// observes the final outcome even if the acknowledgement was lost.
				for live.Err() == nil && !session.IsClosed() {
					if committed, known := indexStatus(session, token); known {
						if committed {
							return nil
						}
						return err
					}
					select {
					case <-live.Done():
						return live.Err()
					case <-time.After(time.Second):
					}
				}
				return ErrOffline
			})
		}()
	}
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

func indexStatus(session *yamux.Session, token string) (bool, bool) {
	stream, err := session.Open()
	if err != nil {
		return false, false
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	var reply message
	if writeFrame(stream, message{Type: "index-status"}) != nil || readFrame(stream, &reply) != nil || reply.Type != "index-status" {
		return false, false
	}
	return reply.ID == token, true
}

func pushIndex(conn net.Conn, items []Item, token string) error {
	if len(items) > MaxEntries {
		return ErrOffline
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	var err error
	var reply message
	if err = writeFrame(conn, message{Type: "index-push", Count: len(items), ID: token}); err != nil {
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
	return nil
}

func serveStream(ctx context.Context, stream net.Conn, read Source) {
	// Bound the initial request. Once streaming, a paused or slow reader
	// may take arbitrarily long to request another verified block. The
	// main closes the stream on request cancellation or session teardown.
	_ = stream.SetDeadline(time.Now().Add(30 * time.Second))
	for {
		var req message
		if readFrame(stream, &req) != nil || req.Type != "proxy-byte-range" || !fingerprint.MatchString(req.ID) || req.Length <= 0 || req.Length > blockSize || req.Offset < 0 {
			return
		}
		b := make([]byte, req.Length)
		if read(ctx, req.ID, req.Offset, b) != nil {
			return
		}
		_ = stream.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if writeFrame(stream, req) != nil {
			return
		}
		if _, err := stream.Write(b); err != nil {
			return
		}
		_ = stream.SetDeadline(time.Time{})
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

// VerifyBlock checks a complete requested block against the indexed bytes.
// Both endpoints check it so changed local bytes never leave the satellite.
func (m Item) VerifyBlock(base int64, data []byte) bool {
	if base < 0 || base >= m.Size || base%blockSize != 0 || int64(len(data)) != min(blockSize, m.Size-base) {
		return false
	}
	offset := base / blockSize * sha256.Size
	if offset+sha256.Size > int64(len(m.Blocks)) {
		return false
	}
	sum := sha256.Sum256(data)
	return bytes.Equal(sum[:], m.Blocks[offset:offset+sha256.Size])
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
		if !f.m.VerifyBlock(base, data) || !f.check() {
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
	m, ok := p.items[digest]
	h.mu.Unlock()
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
	f := &remoteFile{Conn: conn, ctx: ctx, m: m, check: func() bool {
		h.mu.Lock()
		_, indexed := p.items[digest]
		h.mu.Unlock()
		return indexed && !p.session.IsClosed() && p.current() && check() && !p.session.IsClosed()
	}, release: func() { stop(); release() }}
	return f, nil
}
