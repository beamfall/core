package sonicwasm

import (
	"context"
	"errors"
	"math"
	"runtime"
	"testing"

	"github.com/beamfall/core/internal/genassets"
	"github.com/beamfall/core/internal/store"
)

var _ genassets.SonicAnalyzer = Analyzer{}

const rate = 22050

// fixture is Oscillux's committed sonic fixture (crates/oscillux-sonic/tests/
// sonic_record.rs): a 120 BPM kick, a 220.5 Hz triangle pad and xorshift
// noise, stereo at 22.05 kHz, in exact float32 arithmetic.
func fixture(seconds int) []float32 {
	n := seconds * rate
	beat := rate / 2
	state := uint32(0x9E3779B9)
	out := make([]float32, 0, 2*n)
	for i := range n {
		since := i % beat
		var kick float32
		if since < 1764 {
			sign := float32(1)
			if (since/110)%2 != 0 {
				sign = -1
			}
			kick = float32(sign*0.5) / float32(uint32(1)<<(since/441))
		}
		phase := float32(i % 100)
		tri := phase
		if phase >= 50 {
			tri = 100 - phase
		}
		pad := (tri - 25) / 256
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		noise := (float32(state>>16) - 32768) / 1048576
		out = append(out, float32(kick+pad)+noise, float32(kick+pad)-noise/2)
	}
	return out
}

// expected is the committed vector-v1 record of fixture(8) in Oscillux
// (EXPECTED_VECTOR in crates/oscillux-sonic/tests/sonic_record.rs at the
// pinned rev), as float32 bits.
var expected = [Dims]uint32{
	0x3ecca225, 0xbe837674, 0x239e7f3e, 0x3e8fb021, 0x3e8fb021, 0xbdbd4366, 0xbec4e610, 0xbe177915,
	0x3d8adf59, 0xbd381aca, 0xbdaaaaab, 0xbe6d516d, 0x3ebc9eb0, 0x3ed70a3d, 0x3ed70a3d, 0xbe7ad76c,
	0x3e282850, 0x3e04dd4f, 0xbc75773b, 0xbd0e7bf7, 0xbd83c4a7, 0xbdf00895, 0xbdea2191, 0xbdf2e29e,
	0xbdf16e48, 0xbdda253d, 0xbdcfe654, 0xbdba4024, 0xbd9f1fa8, 0xbd86a79c, 0xbd5654d6, 0xbd16a144,
}

func TestAnalyzeMatchesTheOscilluxRecord(t *testing.T) {
	a := New()
	if a.Kind() != store.SonicEmbeddingKind {
		t.Fatalf("Kind = %q", a.Kind())
	}
	samples := fixture(8)
	for run := range 2 {
		v, err := a.Analyze(t.Context(), samples, rate, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) != Dims {
			t.Fatalf("len = %d", len(v))
		}
		for i, x := range v {
			if got := math.Float32bits(x); got != expected[i] {
				t.Fatalf("run %d value %d = %#08x, want %#08x", run, i, got, expected[i])
			}
		}
	}
}

func TestAnalyzeRefusesUnanalysableInput(t *testing.T) {
	a := New()
	cases := map[string]struct {
		samples  []float32
		rate, ch int
	}{
		"short":         {make([]float32, 2*rate/4), rate, 2},
		"low rate":      {make([]float32, 2*8000), 8000, 2},
		"no channels":   {make([]float32, 100), rate, 0},
		"partial frame": {make([]float32, 2*rate+1), rate, 2},
	}
	for name, c := range cases {
		if _, err := a.Analyze(t.Context(), c.samples, c.rate, c.ch); !errors.Is(err, ErrUnanalysable) {
			t.Errorf("%s: err = %v, want ErrUnanalysable", name, err)
		}
	}
}

func TestAnalyzeStopsOnACancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := New().Analyze(ctx, fixture(1), rate, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestDecodeRejectsMalformedRecords(t *testing.T) {
	if _, err := decode(make([]byte, 4*Dims-1)); err == nil {
		t.Fatal("short record accepted")
	}
	nan := make([]byte, 4*Dims)
	nan[3], nan[2] = 0x7f, 0xc0
	if _, err := decode(nan); err == nil {
		t.Fatal("NaN accepted")
	}
}

// BenchmarkNinetySecondExcerpt measures the production excerpt (90 s,
// 22.05 kHz stereo; owner decision D2) end to end through wazero. The
// numbers in design.md come from it.
func BenchmarkNinetySecondExcerpt(b *testing.B) {
	samples := fixture(90)
	a := New()
	if _, err := a.Analyze(b.Context(), samples, rate, 2); err != nil { // compile outside the timer
		b.Fatal(err)
	}
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	b.ResetTimer()
	for b.Loop() {
		if _, err := a.Analyze(b.Context(), samples, rate, 2); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	b.ReportMetric(float64(after.TotalAlloc-before.TotalAlloc)/float64(b.N)/(1<<20), "MiB-alloc/op")
	b.ReportMetric(float64(after.Sys)/(1<<20), "MiB-sys")
}
