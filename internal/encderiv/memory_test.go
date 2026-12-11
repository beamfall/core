package encderiv

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/iotest"
)

func memorySink(t *testing.T, m *SegmentMemory) (string, *LiveSession, *liveSink) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "r"), 0o700); err != nil {
		t.Fatal(err)
	}
	session, err := NewPlainLiveSession(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.UseMemory(m); err != nil {
		t.Fatal(err)
	}
	return dir, session, &liveSink{session: session, rung: "r"}
}

func passPublish(rename func() error) error { return rename() }

func rungFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "r"))
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func readMem(t *testing.T, m *SegmentMemory, path string) []byte {
	t.Helper()
	f, ok := m.Open(path)
	if !ok {
		t.Fatalf("%s not held in memory", filepath.Base(path))
	}
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSegmentMemoryKeepsMediaSegmentsOffDisk(t *testing.T) {
	t.Parallel()
	m := NewSegmentMemory(1<<20, 1<<20)
	dir, _, sink := memorySink(t, m)
	seg := bytes.Repeat([]byte("s"), 4096)
	for name, body := range map[string][]byte{liveInitName: []byte("init"), liveIndexName: []byte("#EXTM3U\n"), "seg00000.m4s": seg} {
		if err := sink.upload(name, bytes.NewReader(body), passPublish); err != nil {
			t.Fatalf("upload %s: %v", name, err)
		}
	}
	got := rungFiles(t, dir)
	if len(got) != 2 || got[0] != liveIndexName || got[1] != liveInitName {
		t.Fatalf("rung directory = %v, want only the playlist and init segment on disk", got)
	}
	path := filepath.Join(dir, "r", "seg00000.m4s")
	if data := readMem(t, m, path); !bytes.Equal(data, seg) {
		t.Fatalf("memory segment = %d bytes, want %d", len(data), len(seg))
	}
	if list := m.List(filepath.Join(dir, "r")); len(list) != 1 || list[0].Name() != "seg00000.m4s" || list[0].Type() != 0 {
		t.Fatalf("List = %v", list)
	}
	if err := sink.upload("seg00000.m4s", bytes.NewReader([]byte("again")), passPublish); !errors.Is(err, errUploadExists) {
		t.Fatalf("duplicate upload = %v, want errUploadExists", err)
	}
	st := m.Stats()
	if st.Used != int64(len(seg)) || st.Segments != 1 || st.Stored != 1 || st.Spilled != 0 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestSegmentMemorySpillsToDiskAtSessionCap(t *testing.T) {
	t.Parallel()
	m := NewSegmentMemory(1<<20, 100)
	dir, _, sink := memorySink(t, m)
	small := bytes.Repeat([]byte("a"), 60)
	big := bytes.Repeat([]byte("b"), 80)
	if err := sink.upload("seg00000.m4s", bytes.NewReader(small), passPublish); err != nil {
		t.Fatal(err)
	}
	// One byte at a time, so the cap is hit mid-upload and the buffered
	// prefix must move to disk intact.
	if err := sink.upload("seg00001.m4s", iotest.OneByteReader(bytes.NewReader(big)), passPublish); err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(filepath.Join(dir, "r", "seg00001.m4s")) // #nosec G304 -- test-owned temporary directory
	if err != nil || !bytes.Equal(onDisk, big) {
		t.Fatalf("spilled segment = %q, %v", onDisk, err)
	}
	if m.Has(filepath.Join(dir, "r", "seg00001.m4s")) {
		t.Fatal("spilled segment is also held in memory")
	}
	st := m.Stats()
	if st.Used != int64(len(small)) || st.Spilled != 1 || st.Peak > 100 {
		t.Fatalf("stats = %+v, want only the first segment held and one spill", st)
	}
	// A spilled name stays first-writer-wins.
	if err := sink.upload("seg00001.m4s", bytes.NewReader(big), passPublish); !errors.Is(err, errUploadExists) {
		t.Fatalf("duplicate of spilled segment = %v", err)
	}
	for _, name := range rungFiles(t, dir) {
		if filepath.Ext(name) == livePartSuffix {
			t.Fatalf("left %s behind", name)
		}
	}
}

func TestSegmentMemoryGlobalCapAcrossSessions(t *testing.T) {
	t.Parallel()
	m := NewSegmentMemory(100, 100)
	_, _, first := memorySink(t, m)
	secondDir, _, second := memorySink(t, m)
	if err := first.upload("seg00000.m4s", bytes.NewReader(make([]byte, 70)), passPublish); err != nil {
		t.Fatal(err)
	}
	if err := second.upload("seg00000.m4s", bytes.NewReader(make([]byte, 70)), passPublish); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(secondDir, "r", "seg00000.m4s")); err != nil {
		t.Fatalf("second session's segment not spilled to disk: %v", err)
	}
	if st := m.Stats(); st.Used != 70 || st.Spilled != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestSegmentMemoryEvictAndDropDir(t *testing.T) {
	t.Parallel()
	m := NewSegmentMemory(1<<20, 1<<20)
	dir, _, sink := memorySink(t, m)
	for i := range 4 {
		if err := sink.upload(fmt.Sprintf("seg%05d.m4s", i), bytes.NewReader(make([]byte, 10)), passPublish); err != nil {
			t.Fatal(err)
		}
	}
	held, _ := m.Open(filepath.Join(dir, "r", "seg00000.m4s"))
	if !m.Evict(filepath.Join(dir, "r", "seg00000.m4s")) {
		t.Fatal("Evict found nothing")
	}
	if data, err := io.ReadAll(held); err != nil || len(data) != 10 {
		t.Fatalf("an open reader lost its segment on eviction: %d, %v", len(data), err)
	}
	if n := m.EvictIf(filepath.Join(dir, "r"), func(name string) bool { return name == "seg00001.m4s" }); n != 1 {
		t.Fatalf("EvictIf = %d", n)
	}
	if st := m.Stats(); st.Used != 20 || st.Evicted != 2 {
		t.Fatalf("stats = %+v", st)
	}
	m.DropDir(filepath.Dir(dir)) // a parent of the session directory
	if st := m.Stats(); st.Used != 0 || st.Segments != 0 {
		t.Fatalf("after DropDir stats = %+v", st)
	}
	if err := sink.upload("seg00009.m4s", bytes.NewReader(make([]byte, 10)), passPublish); !errors.Is(err, ErrLiveSessionClosed) {
		t.Fatalf("upload after DropDir = %v, want ErrLiveSessionClosed", err)
	}
	if names := rungFiles(t, dir); len(names) != 0 {
		t.Fatalf("upload after DropDir left %v on disk", names)
	}
}

func TestSegmentMemoryConcurrentSessionsStayUnderCap(t *testing.T) {
	t.Parallel()
	const limit = 4096
	m := NewSegmentMemory(limit, 1024)
	var wg sync.WaitGroup
	for range 6 {
		dir, _, sink := memorySink(t, m)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 40 {
				name := fmt.Sprintf("seg%05d.m4s", i%20) // duplicates race with themselves
				err := sink.upload(name, iotest.HalfReader(bytes.NewReader(make([]byte, 100))), passPublish)
				if err != nil && !errors.Is(err, errUploadExists) {
					t.Error(err)
					return
				}
				if i%5 == 4 {
					m.EvictIf(filepath.Join(dir, "r"), func(string) bool { return true })
				}
			}
			m.DropDir(dir)
		}()
	}
	wg.Wait()
	st := m.Stats()
	if st.Peak > limit || st.Used != 0 || st.Segments != 0 {
		t.Fatalf("stats = %+v, want peak within %d and nothing left", st, limit)
	}
}

func TestSegmentMemoryRefusesEncryptedSession(t *testing.T) {
	t.Parallel()
	session, err := NewLiveSession(t.TempDir(), "library", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.UseMemory(NewSegmentMemory(1<<20, 0)); err == nil {
		t.Fatal("an encrypted session accepted segment memory")
	}
}

func TestSegmentMemoryStoresSegmentsExactSize(t *testing.T) {
	t.Parallel()
	m := NewSegmentMemory(1<<20, 1<<20)
	dir, session, _ := memorySink(t, m)
	rung := filepath.Join(dir, "r")

	// Many small writes grow the staging buffer past len via append.
	u := &memUpload{s: session, path: filepath.Join(rung, "small.m4s"), rel: filepath.Join("r", "small.m4s")}
	m.mu.Lock()
	m.pending[u.path] = struct{}{}
	m.mu.Unlock()
	for range 1000 {
		if _, err := u.Write(bytes.Repeat([]byte("x"), 33)); err != nil {
			t.Fatal(err)
		}
	}
	if err := u.commit(); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	seg := m.files[u.path].data
	m.mu.Unlock()
	if len(seg) != 33000 || cap(seg) != len(seg) {
		t.Fatalf("upload stored len=%d cap=%d, want cap == len", len(seg), cap(seg))
	}

	// Put copies a slice with large spare capacity.
	big := append(make([]byte, 0, 1<<16), bytes.Repeat([]byte("y"), 1000)...)
	path := filepath.Join(rung, "put.m4s")
	if held, err := m.Put(dir, path, big); !held || err != nil {
		t.Fatalf("Put = %v, %v", held, err)
	}
	m.mu.Lock()
	seg = m.files[path].data
	m.mu.Unlock()
	if len(seg) != 1000 || cap(seg) != len(seg) {
		t.Fatalf("Put stored len=%d cap=%d, want cap == len", len(seg), cap(seg))
	}
	if st := m.Stats(); st.Used != 34000 || st.StoredBytes != 34000 {
		t.Fatalf("stats = %+v, want Used and StoredBytes 34000", st)
	}
}
