package main

import (
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/nodehostd"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestOriginStreamInventory(t *testing.T) {
	tracks := originStreams([]ffmpeg.ProbeStream{
		{Index: 0, Type: "video", Codec: "h264"},
		{Index: 1, Type: "video", Codec: "mjpeg", AttachedPicture: true},
		{Index: 2, Type: "audio", Codec: "ac3", Default: true, Language: "eng", Channels: 6, SampleRate: 48000},
		{Index: 3, Type: "subtitle", Codec: "ass", Forced: true},
	})
	if len(tracks) != 3 || tracks[0].Codec != "h264" || tracks[1].Index != 2 || tracks[1].Codec != "ac3" || tracks[1].Channels != 6 || tracks[1].SampleRate != 48000 || !tracks[1].Default || tracks[1].Language != "eng" || !tracks[2].Forced {
		t.Fatalf("lost stream inventory: %+v", tracks)
	}
}

func TestOriginReconnect(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := openOriginRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	name := "track.mp3"
	if err := root.WriteFile(name, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := root.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]localEntry{"test": {name, info, nodehostd.Item{Digest: "test"}}}
	next, items, err := indexOrigin(t.Context(), root, old)
	if err != nil || len(items) != 1 || items[0].Digest != "test" {
		t.Fatal(err, items)
	}
	if err := root.WriteFile(name, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.Chtimes(name, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := indexOrigin(t.Context(), root, next); err == nil {
		t.Fatal("reused manifest for changed bytes with restored mtime")
	}
	if err := root.Remove(name); err != nil {
		t.Fatal(err)
	}
	_, items, err = indexOrigin(t.Context(), root, next)
	if err != nil || len(items) != 0 {
		t.Fatal(err, items)
	}
	if err := root.WriteFile(name, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, items, err := indexOrigin(t.Context(), root, next); err != nil || len(items) != 0 {
		t.Fatal("empty download blocked index", err)
	}
	if err := root.Remove(name); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("mkfifo"); err != nil {
		t.Skip("mkfifo unavailable")
	}
	cmd := exec.Command("mkfifo", "track.mp3")
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if f, err := openOriginRoot(dir + "/" + name); err == nil {
		_ = f.Close()
		t.Fatal("accepted FIFO as root")
	}
	if err := root.Symlink("/", "alias"); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir("nested", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink(".", "redirect"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"/", dir + "/alias", dir + "/alias/..", dir + "/redirect/nested"} {
		if f, err := openOriginRoot(bad); err == nil {
			_ = f.Close()
			t.Fatal("accepted filesystem root")
		}
	}
	if f, err := (originWalk{root}).Open(name); err == nil {
		_ = f.Close()
		t.Fatal("descended into FIFO")
	}
	result := make(chan error, 1)
	go func() {
		f, e := openOrigin(root, name)
		if f != nil {
			_ = f.Close()
		}
		result <- e
	}()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("accepted FIFO")
		}
	case <-time.After(time.Second):
		if f, e := root.OpenFile(name, os.O_RDWR, 0); e == nil {
			_ = f.Close()
		}
		t.Fatal("blocked on FIFO")
	}
}
