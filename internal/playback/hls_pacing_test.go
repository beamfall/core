//go:build unix

package playback

import (
	"bytes"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func newTestStagePublisher(t *testing.T, gen int) (*stagePublisher, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	p, err := newStagePublisher(root, gen)
	if err != nil {
		t.Fatal(err)
	}
	return p, dir
}

func writeStagedFile(t *testing.T, dir, sub, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, sub, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func noStageLimit() int { return math.MaxInt }

func testInitSegment() []byte {
	return append(mp4Box("ftyp", []byte("iso6\x00\x00\x00\x00")), mp4Box("moov", make([]byte, 16))...)
}

func assertNoEntry(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s: want no entry, got %v", path, err)
	}
}

func assertFileBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path) // #nosec G304,G703 -- path is beneath a test-owned temporary directory.
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s: got %q, want %q", path, got, want)
	}
}

func TestStagePublishRejectsSymlinkFifoHardlinkTruncated(t *testing.T) {
	name := stagedSegmentName(0)
	cases := map[string]func(t *testing.T, stage string){
		"symlink": func(t *testing.T, stage string) {
			outside := filepath.Join(t.TempDir(), "outside.m4s")
			if err := os.WriteFile(outside, mediaSegment(), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(stage, name)); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { assertFileBytes(t, outside, mediaSegment()) })
		},
		"fifo": func(t *testing.T, stage string) {
			if err := unix.Mkfifo(filepath.Join(stage, name), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"hardlink": func(t *testing.T, stage string) {
			other := writeStagedFile(t, stage, "", "other.m4s", mediaSegment())
			if err := os.Link(other, filepath.Join(stage, name)); err != nil {
				t.Fatal(err)
			}
		},
		"truncated": func(t *testing.T, stage string) {
			seg := mediaSegment()
			writeStagedFile(t, stage, "", name, seg[:len(seg)-4])
		},
	}
	for label, setup := range cases {
		t.Run(label, func(t *testing.T) {
			p, dir := newTestStagePublisher(t, 1)
			setup(t, filepath.Join(dir, p.stage))
			done := make(chan error, 1)
			go func() {
				_, err := p.Commit(0)
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, errStagedOutput) {
					t.Fatalf("Commit: got %v, want errStagedOutput", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Commit blocked")
			}
			if _, ok := p.commit(0); ok {
				t.Fatal("refused entry recorded in the validated-commit set")
			}
			if err := p.Publish(noStageLimit); err != nil {
				t.Fatal(err)
			}
			assertNoEntry(t, filepath.Join(dir, name))
			assertNoEntry(t, filepath.Join(dir, p.verify, name))
			closed := make(chan error, 1)
			go func() { closed <- p.Close() }()
			select {
			case err := <-closed:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Close blocked")
			}
			assertNoEntry(t, filepath.Join(dir, p.stage))
		})
	}
}

func TestStagePublishRejectsSymlinkEscape(t *testing.T) {
	name := stagedSegmentName(0)
	t.Run("public entry symlink is replaced, not followed", func(t *testing.T) {
		p, dir := newTestStagePublisher(t, 1)
		outside := filepath.Join(t.TempDir(), "outside.m4s")
		foreign := append(mediaSegment(), mp4Box("free", []byte("foreign"))...)
		if err := os.WriteFile(outside, foreign, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		writeStagedFile(t, dir, p.stage, name, mediaSegment())
		if _, err := p.Commit(0); err != nil {
			t.Fatal(err)
		}
		if err := p.Publish(noStageLimit); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("public entry: %v, %v; want a regular file", info, err)
		}
		assertFileBytes(t, filepath.Join(dir, name), mediaSegment())
		assertFileBytes(t, outside, foreign)
	})
	t.Run("stage dir symlinked outside the root", func(t *testing.T) {
		p, dir := newTestStagePublisher(t, 1)
		outsideDir := t.TempDir()
		outside := writeStagedFile(t, outsideDir, "", name, mediaSegment())
		if err := os.Remove(filepath.Join(dir, p.stage)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, filepath.Join(dir, p.stage)); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Commit(0); err == nil {
			t.Fatal("Commit followed a stage symlink out of the root")
		}
		assertFileBytes(t, outside, mediaSegment())
		assertNoEntry(t, filepath.Join(dir, p.verify, name))
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
		assertFileBytes(t, outside, mediaSegment())
	})
}

func TestInitCopyRejectsOversizedBeforeRead(t *testing.T) {
	p, dir := newTestStagePublisher(t, 1)
	path := writeStagedFile(t, dir, p.stage, initSegmentName, testInitSegment())
	if err := os.Truncate(path, 64<<20); err != nil {
		t.Fatal(err)
	}
	read := false
	p.afterInitStat = func() { read = true }
	if err := p.CopyInit(); !errors.Is(err, errInitOversized) {
		t.Fatalf("CopyInit: got %v, want errInitOversized", err)
	}
	if read {
		t.Fatal("oversized init reached the read")
	}
	assertNoEntry(t, filepath.Join(dir, initSegmentName))
	assertNoEntry(t, filepath.Join(dir, p.initDir, initSegmentName))
}

func TestInitCopyCapsReadWhenFileGrowsAfterStat(t *testing.T) {
	p, dir := newTestStagePublisher(t, 1)
	path := writeStagedFile(t, dir, p.stage, initSegmentName, testInitSegment())
	p.afterInitStat = func() {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0) // #nosec G304,G703 -- path is beneath a test-owned temporary directory.
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		if _, err := f.Write(make([]byte, maxInitSegmentBytes)); err != nil {
			t.Error(err)
		}
	}
	if err := p.CopyInit(); !errors.Is(err, errInitOversized) {
		t.Fatalf("CopyInit: got %v, want errInitOversized", err)
	}
	assertNoEntry(t, filepath.Join(dir, initSegmentName))
	assertNoEntry(t, filepath.Join(dir, p.initDir, initSegmentName))
}

func TestEmptyMediaCandidateNeverPublic(t *testing.T) {
	p, dir := newTestStagePublisher(t, 1)
	name := stagedSegmentName(0)
	empty := append(emptySegment(), mp4Box("mdat", nil)...)
	writeStagedFile(t, dir, p.stage, name, empty)
	gotEmpty, err := p.Commit(0)
	if err != nil {
		t.Fatal(err)
	}
	if !gotEmpty {
		t.Fatal("Commit: want an empty-media commit")
	}
	if c, ok := p.commit(0); !ok || !c.empty || c.public {
		t.Fatalf("commit set entry: %+v, %v; want a private empty commit", c, ok)
	}
	if err := p.Publish(noStageLimit); err != nil {
		t.Fatal(err)
	}
	assertNoEntry(t, filepath.Join(dir, name))
	assertNoEntry(t, filepath.Join(dir, p.verify, name))
	assertNoEntry(t, filepath.Join(dir, p.stage, name))
}

func TestStagePublishKeepsValidExistingEntry(t *testing.T) {
	name := stagedSegmentName(0)
	first := mediaSegment()
	second := append(mediaSegment(), mp4Box("free", []byte("second"))...)
	t.Run("valid existing entry stays", func(t *testing.T) {
		p, dir := newTestStagePublisher(t, 1)
		writeStagedFile(t, dir, "", name, first)
		writeStagedFile(t, dir, p.stage, name, second)
		if _, err := p.Commit(0); err != nil {
			t.Fatal(err)
		}
		if err := p.Publish(noStageLimit); err != nil {
			t.Fatal(err)
		}
		assertFileBytes(t, filepath.Join(dir, name), first)
		assertNoEntry(t, filepath.Join(dir, p.verify, name))
		if c, _ := p.commit(0); !c.public {
			t.Fatal("kept entry not recorded as public")
		}
	})
	t.Run("invalid existing entry is replaced", func(t *testing.T) {
		p, dir := newTestStagePublisher(t, 1)
		writeStagedFile(t, dir, "", name, first[:len(first)-3])
		writeStagedFile(t, dir, p.stage, name, second)
		if _, err := p.Commit(0); err != nil {
			t.Fatal(err)
		}
		if err := p.Publish(noStageLimit); err != nil {
			t.Fatal(err)
		}
		assertFileBytes(t, filepath.Join(dir, name), second)
	})
}

func TestPublishRespectsLimitAtEachRename(t *testing.T) {
	p, dir := newTestStagePublisher(t, 1)
	for n := range 4 {
		writeStagedFile(t, dir, p.stage, stagedSegmentName(n), mediaSegment())
		if _, err := p.Commit(n); err != nil {
			t.Fatal(err)
		}
	}
	// The limit drops from 3 to 1 after the first rename.
	calls := 0
	if err := p.Publish(func() int {
		calls++
		if calls == 1 {
			return 3
		}
		return 1
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("limit read %d times, want once per rename attempt (3)", calls)
	}
	for n := range 4 {
		public := filepath.Join(dir, stagedSegmentName(n))
		retained := filepath.Join(dir, p.verify, stagedSegmentName(n))
		if n <= 1 {
			assertFileBytes(t, public, mediaSegment())
			assertNoEntry(t, retained)
		} else {
			assertNoEntry(t, public)
			assertFileBytes(t, retained, mediaSegment())
		}
	}
	if err := p.Publish(func() int { return 3 }); err != nil {
		t.Fatal(err)
	}
	for n := range 4 {
		assertFileBytes(t, filepath.Join(dir, stagedSegmentName(n)), mediaSegment())
	}
}

func TestInitDeletedThenRefetchedFromInitCopy(t *testing.T) {
	p, dir := newTestStagePublisher(t, 1)
	init := testInitSegment()
	stageInit := writeStagedFile(t, dir, p.stage, initSegmentName, init)
	if err := p.CopyInit(); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(dir, initSegmentName)
	assertFileBytes(t, public, init)
	assertFileBytes(t, filepath.Join(dir, p.initDir, initSegmentName), init)
	// Neither the public entry nor the stage holds init any more: the encoder
	// is not asked to write it again.
	for _, path := range []string{public, stageInit} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.RestoreInit(); err != nil {
		t.Fatal(err)
	}
	assertFileBytes(t, public, init)
	assertNoEntry(t, filepath.Join(dir, p.initTemp()))
	// A present public entry is left alone.
	if err := p.RestoreInit(); err != nil {
		t.Fatal(err)
	}
	assertFileBytes(t, public, init)
}

func TestStagedPublishCrashMidPublishPurges(t *testing.T) {
	p, dir := newTestStagePublisher(t, 1)
	init := testInitSegment()
	writeStagedFile(t, dir, p.stage, initSegmentName, init)
	if err := p.CopyInit(); err != nil {
		t.Fatal(err)
	}
	writeStagedFile(t, dir, p.stage, stagedSegmentName(0), mediaSegment())
	if _, err := p.Commit(0); err != nil {
		t.Fatal(err)
	}
	if err := p.Publish(noStageLimit); err != nil {
		t.Fatal(err)
	}
	// The process dies mid-publish: segment 1 sits in verify past the limit,
	// segment 2 is a partial staged write, and an init republish left its temp
	// file behind. Close never runs.
	writeStagedFile(t, dir, p.stage, stagedSegmentName(1), mediaSegment())
	if _, err := p.Commit(1); err != nil {
		t.Fatal(err)
	}
	if err := p.Publish(func() int { return 0 }); err != nil {
		t.Fatal(err)
	}
	writeStagedFile(t, dir, p.stage, stagedSegmentName(2)+".tmp", mediaSegment()[:5])
	writeStagedFile(t, dir, "", p.initTemp(), init[:5])

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := purgeStagedOutput(root); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	want := []string{initSegmentName, stagedSegmentName(0)}
	if len(names) != len(want) || names[0] != want[0] || names[1] != want[1] {
		t.Fatalf("after purge: %v, want %v", names, want)
	}
	assertFileBytes(t, filepath.Join(dir, initSegmentName), init)
	assertFileBytes(t, filepath.Join(dir, stagedSegmentName(0)), mediaSegment())
	// The next run can reuse the generation number.
	next, err := newStagePublisher(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}
