package cdgrender

import (
	"bytes"
	"context"
	goruntime "runtime"
	"testing"
)

// BenchmarkRenderStartup measures one Render that draws a single frame, the
// shape of an encode that ends right after it starts (CORE-3262).
func BenchmarkRenderStartup(b *testing.B) {
	stream := lyricTrack(2)
	if _, _, err := compile(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		o := Options{Width: 960, Height: 540, FPS: 30, Start: 0, Tempo: 1}
		if err := Render(context.Background(), bytes.NewReader(stream), &frameCounter{n: 960 * 540 * 4}, o); err != nil {
			b.Fatal(err)
		}
	}
}

// TestRenderReusesGuestMemory: a render starts from a pooled guest memory
// instead of growing a fresh 36 MB one, so a run of renders allocates a
// fraction of that each (CORE-3262: 37.9 MB per Render before, 1.4 MB after).
// The bound is loose because sync.Pool may drop buffers at a collection, and
// drops one Put in four under -race.
func TestRenderReusesGuestMemory(t *testing.T) {
	if raceEnabled {
		// Under -race the pool drops one Put in four at random, so a run of 12
		// renders loses 4 or more buffers by chance in roughly a third of runs
		// and no fixed bound separates that from a lost pool. The normal build
		// holds the 16 MiB bound.
		t.Skip("sync.Pool drops Puts at random under -race")
	}
	stream := lyricTrack(2)
	o := Options{Width: 960, Height: 540, FPS: 30, Start: 0, Tempo: 1}
	render := func() {
		if err := Render(context.Background(), bytes.NewReader(stream), &frameCounter{n: 960 * 540 * 4}, o); err != nil {
			t.Fatal(err)
		}
	}
	render() // compiles the module and primes the pool
	const runs = 12
	var before, after goruntime.MemStats
	goruntime.ReadMemStats(&before)
	for range runs {
		render()
	}
	goruntime.ReadMemStats(&after)
	perRender := (after.TotalAlloc - before.TotalAlloc) / runs
	t.Logf("allocated per Render: %d KiB", perRender>>10)
	if perRender > 16<<20 {
		t.Fatalf("Render allocates %d MiB each, want the guest memory reused (under 16 MiB)", perRender>>20)
	}
}
