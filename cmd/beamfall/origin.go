package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/nodehostd"
	"github.com/beamfall/core/internal/remoteaccess"
	mediascan "github.com/beamfall/core/internal/scan"
)

type localEntry struct {
	name string
	info os.FileInfo
	item nodehostd.Item
}

func runOrigin(ctx context.Context, data string) error {
	identity, err := remoteaccess.LoadOrCreateSelfSigned(filepath.Join(data, "origin-identity"))
	if err != nil {
		return err
	}
	pin, err := identity.ServerSPKIPin(ctx)
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	binary, err := os.Open(filepath.Clean(executable))
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(hash, binary)
	_ = binary.Close()
	if err != nil {
		return err
	}
	build := hex.EncodeToString(hash.Sum(nil))
	fmt.Printf("Identity %s %s\n", pin, build)
	rootPath := os.Getenv("BEAMFALL_ORIGIN_ROOT")
	if rootPath == "" {
		return nil
	}
	cfg := nodehostd.DialConfig{Addr: os.Getenv("BEAMFALL_ORIGIN_MAIN"), MainSPKIPin: os.Getenv("BEAMFALL_ORIGIN_PIN"), NodeCert: identity.TLSConfig().Certificates[0]}
	if !filepath.IsAbs(rootPath) || filepath.Clean(rootPath) == "/" || cfg.MainSPKIPin == "" || cfg.Addr == "" {
		return errors.New("select an absolute media folder and confirm a pinned main")
	}
	root, err := openOriginRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	source, items, err := indexOrigin(ctx, root, nil)
	if err != nil {
		return err
	}
	fmt.Printf("Indexed %d\n", len(items))
	var sourceMu sync.RWMutex
	var pending map[string]localEntry
	rescans := make(chan os.Signal, 1)
	signal.Notify(rescans, syscall.SIGHUP)
	defer signal.Stop(rescans)
	refresh := func(live context.Context, publish func([]nodehostd.Item) error) {
		for {
			select {
			case <-live.Done():
				return
			case <-rescans:
			}
			next, batch, err := indexOrigin(live, root, nil)
			if err != nil || live.Err() != nil {
				fmt.Println("Refresh failed")
				continue
			}
			// A request can arrive before the publish acknowledgement. Only
			// digests from this completed scan may supplement the current map.
			sourceMu.Lock()
			pending = next
			sourceMu.Unlock()
			err = publish(batch)
			sourceMu.Lock()
			if err == nil {
				source = next
			}
			pending = nil
			sourceMu.Unlock()
			if err != nil {
				fmt.Println("Refresh failed")
				continue
			}
			fmt.Printf("Indexed %d\n", len(batch))
		}
	}
	read := func(ctx context.Context, digest string, offset int64, b []byte) error {
		sourceMu.RLock()
		e, ok := pending[digest]
		if !ok {
			e, ok = source[digest]
		}
		sourceMu.RUnlock()
		if !ok || offset < 0 || offset > e.info.Size()-int64(len(b)) {
			return nodehostd.ErrOffline
		}
		f, err := openOrigin(root, e.name)
		if err != nil {
			return err
		}
		defer f.Close()
		if !unchanged(f, e.info) {
			return nodehostd.ErrOffline
		}
		if _, err = f.ReadAt(b, offset); err != nil {
			return err
		}
		if !unchanged(f, e.info) || !e.item.VerifyBlock(offset, b) {
			return nodehostd.ErrOffline
		}
		return ctx.Err()
	}
	delay := time.Second
	for ctx.Err() == nil {
		if err == nil {
			_ = nodehostd.AttachRefreshing(ctx, cfg, build, items, read, func() { fmt.Printf("Connected %d\n", len(items)); delay = time.Second }, refresh)
			if ctx.Err() != nil {
				break
			}
			fmt.Println("Disconnected")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		delay = min(30*time.Second, delay*2)
		// Rewalk even when the first connection failed. Reuse verified
		// manifests so a long outage doesn't repeatedly hash the whole drive.
		next, batch, scanErr := indexOrigin(ctx, root, source)
		err = scanErr
		if err == nil {
			source, items = next, batch
		} else {
			fmt.Println("Refresh failed; retrying")
		}
	}
	return nil
}

func unchanged(f *os.File, before os.FileInfo) bool {
	now, err := f.Stat()
	return err == nil && now.Mode().IsRegular() && os.SameFile(before, now) && now.Size() == before.Size() && now.ModTime().Equal(before.ModTime())
}

func openOriginRoot(name string) (*os.Root, error) {
	if !filepath.IsAbs(name) {
		return nil, nodehostd.ErrOffline
	}
	// Cleaning a parent component after a symlink can select a different
	// directory than the one the operator approved.
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if part == ".." {
			return nil, nodehostd.ErrOffline
		}
	}
	name = filepath.Clean(name)
	anchor, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	relative, err := filepath.Rel("/", name)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		_ = anchor.Close()
		return nil, nodehostd.ErrOffline
	}
	// Validate and retain each directory descriptor before descending. Do not
	// re-resolve a validated prefix through a mutable absolute pathname.
	for _, part := range strings.Split(relative, string(os.PathSeparator)) {
		child, err := originDirectory(anchor, part)
		_ = anchor.Close()
		if err != nil {
			return nil, err
		}
		anchor = child
	}
	return anchor, nil
}

func originDirectory(parent *os.Root, part string) (*os.Root, error) {
	before, err := parent.Lstat(part)
	if err != nil || !before.IsDir() {
		return nil, nodehostd.ErrOffline
	}
	// A trailing dot forces directory lookup even after a FIFO substitution.
	child, err := parent.OpenRoot(part + string(os.PathSeparator) + ".")
	if err != nil {
		return nil, err
	}
	now, err := child.Stat(".")
	if err != nil || !os.SameFile(before, now) {
		_ = child.Close()
		return nil, nodehostd.ErrOffline
	}
	return child, nil
}

func openOrigin(root *os.Root, name string) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nodehostd.ErrOffline
	}
	// A FIFO can replace the file between Lstat and open.
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// WalkDir must also open directories nonblocking if an entry is swapped
// for a FIFO between enumeration and descent. fs.ReadDir sorts the result.
type originWalk struct{ root *os.Root }

func (w originWalk) Open(name string) (fs.File, error) {
	before, err := w.root.Lstat(name)
	if err != nil || !before.IsDir() {
		return nil, nodehostd.ErrOffline
	}
	f, err := w.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	now, err := f.Stat()
	if err != nil || !os.SameFile(before, now) {
		_ = f.Close()
		return nil, nodehostd.ErrOffline
	}
	return f, nil
}

func indexOrigin(ctx context.Context, root *os.Root, previous map[string]localEntry) (map[string]localEntry, []nodehostd.Item, error) {
	byName := make(map[string]localEntry, len(previous))
	for _, e := range previous {
		byName[e.name] = e
	}
	files := make(map[string]localEntry)
	var items []nodehostd.Item
	runner := ffmpeg.New()
	runner.SetHardeningShim(ffmpeg.DefaultShimPath())
	budget := nodehostd.MaxIndexBytes
	err := fs.WalkDir(originWalk{root}, ".", func(name string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			return walkErr
		}
		if name == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || strings.HasSuffix(strings.ToLower(d.Name()), ".app") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if !nodehostd.MediaExtension(strings.TrimPrefix(ext, ".")) {
			return nil
		}
		info, err := d.Info()
		if err == nil && info.Size() == 0 {
			return nil
		}
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("incomplete media entry")
		}
		f, err := openOrigin(root, name)
		if err != nil {
			return err
		}
		defer f.Close()
		if !unchanged(f, info) {
			return errors.New("media changed during scan")
		}
		old, cached := byName[name]
		m := old.item
		if !cached || !mediascan.SameRevision(info, old.info) {
			probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			probe, err := runner.ProbeOrigin(probeCtx, f, name)
			cancel()
			if err != nil || probe.DurationSeconds < 1 || !unchanged(f, info) {
				return errors.New("incomplete media probe")
			}
			m = nodehostd.Item{Class: "audio", Title: strings.TrimSuffix(d.Name(), filepath.Ext(name)), Container: probe.Container, Codec: probe.AudioCodec, Size: info.Size(), Duration: probe.DurationSeconds, Width: probe.VideoWidth, Height: probe.VideoHeight, Extension: ext[1:]}
			if probe.HasVideo && !probe.AudioWithAttachedPicture() {
				m.Class = "video"
				m.Codec = probe.VideoCodec
			}
			m.Streams = originStreams(probe.Streams)
			if err := m.Commit(ctx, f); err != nil {
				return err
			}
			if !unchanged(f, info) {
				return errors.New("media changed while indexing")
			}
			if !m.Valid() {
				return errors.New("invalid media metadata")
			}
		}
		if _, duplicate := files[m.Digest]; duplicate {
			return nil
		}
		budget -= int(m.IndexCost())
		if budget < 0 || len(items) >= nodehostd.MaxEntries {
			return errors.New("select a smaller origin folder")
		}
		files[m.Digest] = localEntry{name, info, m}
		items = append(items, m)
		return nil
	})
	return files, items, err
}

func originStreams(streams []ffmpeg.ProbeStream) []nodehostd.Stream {
	out := make([]nodehostd.Stream, 0, len(streams))
	for _, s := range streams {
		if s.AttachedPicture || (s.Type != "audio" && s.Type != "video" && s.Type != "subtitle") {
			continue
		}
		out = append(out, nodehostd.Stream{
			Index:           s.Index,
			Type:            s.Type,
			Codec:           s.Codec,
			Profile:         s.Profile,
			Level:           s.Level,
			Language:        s.Language,
			Default:         s.Default,
			Forced:          s.Forced,
			HearingImpaired: s.HearingImpaired,
			VisualImpaired:  s.VisualImpaired,
			Commentary:      s.Commentary,
			Channels:        s.Channels,
			ChannelLayout:   s.ChannelLayout,
			BitDepth:        s.BitDepth,
			ColorTransfer:   s.ColorTransfer,
			ColorPrimaries:  s.ColorPrimaries,
			HDR10Plus:       s.HDR10Plus,
			DoViProfile:     s.DoViProfile,
			DoViBLCompatID:  s.DoViBLCompatID,

			SampleAspectRatio:     s.SampleAspectRatio,
			FieldOrder:            s.FieldOrder,
			SampleRate:            s.SampleRate,
			EncoderDelaySamples:   s.EncoderDelaySamples,
			EncoderPaddingSamples: s.EncoderPaddingSamples,
			DecodedSamples:        s.DecodedSamples,
		})
	}
	return out
}
