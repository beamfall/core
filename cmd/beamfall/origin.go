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
	"path/filepath"
	"strings"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/nodehostd"
	"github.com/beamfall/core/internal/remoteaccess"
)

type localEntry struct {
	name string
	info os.FileInfo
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
	binary, err := os.Open(executable)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(hash, binary)
	binary.Close()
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
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	source, items, err := indexOrigin(ctx, root)
	if err != nil {
		return err
	}
	fmt.Printf("Indexed %d\n", len(items))
	read := func(ctx context.Context, digest string, offset int64, b []byte) error {
		e, ok := source[digest]
		if !ok || offset < 0 || offset > e.info.Size()-int64(len(b)) {
			return nodehostd.ErrOffline
		}
		f, err := root.Open(e.name)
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
		if !unchanged(f, e.info) {
			return nodehostd.ErrOffline
		}
		return ctx.Err()
	}
	delay := time.Second
	for ctx.Err() == nil {
		connected := false
		_ = nodehostd.Attach(ctx, cfg, build, items, read, func() { connected = true; fmt.Printf("Connected %d\n", len(items)); delay = time.Second })
		if ctx.Err() != nil {
			break
		}
		fmt.Println("Disconnected")
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		delay = min(30*time.Second, delay*2)
		if connected {
			source, items, err = indexOrigin(ctx, root)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func unchanged(f *os.File, before os.FileInfo) bool {
	now, err := f.Stat()
	return err == nil && now.Mode().IsRegular() && os.SameFile(before, now) && now.Size() == before.Size() && now.ModTime().Equal(before.ModTime())
}

func indexOrigin(ctx context.Context, root *os.Root) (map[string]localEntry, []nodehostd.Item, error) {
	files := make(map[string]localEntry)
	var items []nodehostd.Item
	runner := ffmpeg.New()
	runner.SetHardeningShim(ffmpeg.DefaultShimPath())
	budget := nodehostd.MaxIndexBytes
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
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
		switch ext {
		case ".mp3", ".flac", ".m4a", ".m4b", ".aac", ".wav", ".opus", ".ogg", ".mp4", ".mov", ".m4v", ".mkv", ".webm", ".avi":
		default:
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return errors.New("incomplete media entry")
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		if !unchanged(f, info) {
			return errors.New("media changed during scan")
		}
		probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		probe, err := runner.ProbeOrigin(probeCtx, f, name)
		cancel()
		if err != nil || probe.DurationSeconds < 1 || !unchanged(f, info) {
			return errors.New("incomplete media probe")
		}
		m := nodehostd.Item{Class: "audio", Title: strings.TrimSuffix(d.Name(), filepath.Ext(name)), Container: probe.Container, Codec: probe.AudioCodec, Size: info.Size(), Duration: probe.DurationSeconds, Width: probe.VideoWidth, Height: probe.VideoHeight, Extension: ext[1:]}
		if probe.HasVideo && !probe.AudioWithAttachedPicture() {
			m.Class = "video"
			m.Codec = probe.VideoCodec
		}
		if err := m.Commit(ctx, f); err != nil {
			return err
		}
		if !unchanged(f, info) {
			return errors.New("media changed while indexing")
		}
		if !m.Valid() {
			return errors.New("invalid media metadata")
		}
		if _, duplicate := files[m.Digest]; duplicate {
			return nil
		}
		budget -= len(m.Blocks)
		if budget < 0 || len(items) >= nodehostd.MaxEntries {
			return errors.New("select a smaller origin folder")
		}
		files[m.Digest] = localEntry{name, info}
		items = append(items, m)
		return nil
	})
	return files, items, err
}
