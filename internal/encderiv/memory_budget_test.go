package encderiv

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// uploadCharge reads a sink's and its session's cumulative upload charge.
func uploadCharge(s *LiveSession, k *liveSink) (run, session int64) {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	return k.uploadedBytes, s.uploadedBytes
}

// TestEvictedMemorySegmentGivesBackItsUploadCharge: the live run and session
// upload caps (48 and 96 GiB) bound scratch growth. A segment held only in
// memory leaves nothing behind once evicted, so it stops counting; one that
// spilled to disk keeps its charge.
func TestEvictedMemorySegmentGivesBackItsUploadCharge(t *testing.T) {
	t.Parallel()
	for name, evict := range map[string]func(m *SegmentMemory, dir string) int{
		"Evict": func(m *SegmentMemory, dir string) int {
			n := 0
			for _, seg := range []string{"seg00000.m4s", "seg00001.m4s"} {
				if m.Evict(filepath.Join(dir, "r", seg)) {
					n++
				}
			}
			return n
		},
		"EvictIf": func(m *SegmentMemory, dir string) int {
			return m.EvictIf(filepath.Join(dir, "r"), func(string) bool { return true })
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := NewSegmentMemory(1<<20, 1<<20)
			dir, session, sink := memorySink(t, m)
			seg := bytes.Repeat([]byte("s"), 4096)
			for _, name := range []string{"seg00000.m4s", "seg00001.m4s"} {
				if err := sink.upload(name, bytes.NewReader(seg), passPublish); err != nil {
					t.Fatal(err)
				}
			}
			wantEach := int64(len(seg)) + liveUploadFileOverhead
			if run, sess := uploadCharge(session, sink); run != 2*wantEach || sess != 2*wantEach {
				t.Fatalf("charged run %d session %d, want %d each", run, sess, 2*wantEach)
			}
			if n := evict(m, dir); n != 2 {
				t.Fatalf("evicted %d segments, want 2", n)
			}
			if run, sess := uploadCharge(session, sink); run != 0 || sess != 0 {
				t.Fatalf("after eviction run %d session %d, want both refunded", run, sess)
			}
		})
	}
}

func TestEvictRefundsOnlyMemoryOnlySegments(t *testing.T) {
	t.Parallel()
	m := NewSegmentMemory(1<<20, 100)
	dir, session, sink := memorySink(t, m)
	small := bytes.Repeat([]byte("a"), 60)
	big := bytes.Repeat([]byte("b"), 80) // passes the session cap, so it spills to disk
	if err := sink.upload("seg00000.m4s", bytes.NewReader(small), passPublish); err != nil {
		t.Fatal(err)
	}
	if err := sink.upload("seg00001.m4s", bytes.NewReader(big), passPublish); err != nil {
		t.Fatal(err)
	}
	run, sess := uploadCharge(session, sink)
	if want := int64(len(small)+len(big)) + 2*liveUploadFileOverhead; run != want || sess != want {
		t.Fatalf("charged run %d session %d, want %d", run, sess, want)
	}
	if !m.Evict(filepath.Join(dir, "r", "seg00000.m4s")) {
		t.Fatal("the memory segment was not held")
	}
	if m.Evict(filepath.Join(dir, "r", "seg00000.m4s")) {
		t.Fatal("evicting twice reported a second segment")
	}
	if m.Evict(filepath.Join(dir, "r", "seg00001.m4s")) {
		t.Fatal("the spilled segment is held in memory")
	}
	run, sess = uploadCharge(session, sink)
	if want := int64(len(big)) + liveUploadFileOverhead; run != want || sess != want {
		t.Fatalf("after eviction run %d session %d, want only the spilled segment's %d", run, sess, want)
	}
}

// TestEvictedSegmentsKeepRunUnderItsUploadCap: a run that streams more memory
// segments than the cap allows, evicting as it goes, is never refused, where
// before it failed with errUploadBudget once the cumulative total crossed.
func TestEvictedSegmentsKeepRunUnderItsUploadCap(t *testing.T) {
	m := NewSegmentMemory(1<<20, 1<<20)
	dir, session, sink := memorySink(t, m)
	seg := bytes.Repeat([]byte("s"), 4096)
	// Start with room for three segments' charge under both caps.
	room := 3 * (int64(len(seg)) + liveUploadFileOverhead)
	sink.uploadedBytes = liveRunUploadBytes - room
	session.uploadedBytes = liveSessionUploadBytes - room
	for i := range 12 {
		name := fmt.Sprintf("seg%05d.m4s", i)
		if err := sink.upload(name, bytes.NewReader(seg), passPublish); err != nil {
			t.Fatalf("segment %d: %v", i, err)
		}
		m.Evict(filepath.Join(dir, "r", name))
	}
	// Without eviction the cap still refuses.
	var refused error
	for i := 12; i < 20 && refused == nil; i++ {
		refused = sink.upload(fmt.Sprintf("seg%05d.m4s", i), bytes.NewReader(seg), passPublish)
	}
	if !errors.Is(refused, errUploadBudget) {
		t.Fatalf("unevicted uploads past the cap = %v, want errUploadBudget", refused)
	}
	if _, err := os.Stat(filepath.Join(dir, "r", "seg00012.m4s")); err == nil {
		t.Fatal("a memory segment reached the disk")
	}
}
