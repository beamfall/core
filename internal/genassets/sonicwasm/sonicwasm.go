// Package sonicwasm is the built-in sonic analyser (CORE-3112, OpenSpec
// core-1974-sonic-similarity): Oscillux's oscillux-sonic WASI command,
// embedded at the build pinned in pin.json and run in-process by wazero, so
// the server stays one binary and Oscillux stays the only DSP source (owner
// decision D1 on CORE-3070). The module sees only its arguments, stdin and
// stdout: no files, network or real clock. Nothing leaves the server.
package sonicwasm

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"

	"github.com/beamfall/core/internal/store"
)

//go:embed oscillux-sonic.wasm
var module []byte

// Dims is the length of a sonic-v1 vector (Oscillux SONIC_VECTOR_V1_DIMS).
const Dims = 32

// exitUnanalysable is the command's status for input it cannot profile (under
// half a second, below 16 kHz, no channels).
const exitUnanalysable = 1

// ErrUnanalysable reports input the profile refuses. Retrying the same file
// gives the same answer.
var ErrUnanalysable = errors.New("sonicwasm: input is too short or too narrow to analyse")

var (
	compileOnce sync.Once
	wasmRuntime wazero.Runtime
	compiled    wazero.CompiledModule
	compileErr  error
)

// compile builds the module once per process, on first use, so a server with
// no sonic-enabled Library never pays for it. Instances of the shared compiled
// module may run concurrently.
func compile() (wazero.Runtime, wazero.CompiledModule, error) {
	compileOnce.Do(func() {
		ctx := context.Background()
		rt := wazero.NewRuntime(ctx)
		if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
			compileErr = fmt.Errorf("sonicwasm: instantiating WASI: %w", err)
			return
		}
		cm, err := rt.CompileModule(ctx, module)
		if err != nil {
			compileErr = fmt.Errorf("sonicwasm: compiling the analyser: %w", err)
			return
		}
		wasmRuntime, compiled = rt, cm
	})
	return wasmRuntime, compiled, compileErr
}

// Analyzer runs the vector-v1 record of oscillux-sonic. It implements
// genassets.SonicAnalyzer.
type Analyzer struct{}

// New returns the built-in analyser. It does no work until the first Analyze.
func New() Analyzer { return Analyzer{} }

// Kind is the media_embedding kind of the vectors (sonic-v1).
func (Analyzer) Kind() store.EmbeddingKind { return store.SonicEmbeddingKind }

// stderrLimit bounds the diagnostics kept from one run.
const stderrLimit = 4096

type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	if room := stderrLimit - len(t.b); room > 0 {
		t.b = append(t.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// ctxReader fails reads once ctx ends. The command reads all of stdin before
// it analyses, so a cancelled run stops at once while reading and otherwise
// finishes its one analysis (about a second for the 90 s excerpt) first. The
// runtime does not close modules on context done, which would slow every
// guest call (see internal/ffmpeg/cdgrender).
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Analyze returns the sonic-v1 vector of interleaved samples at sampleRate
// and channels. It returns ErrUnanalysable for input the profile refuses.
func (Analyzer) Analyze(ctx context.Context, samples []float32, sampleRate, channels int) ([]float32, error) {
	if sampleRate <= 0 || channels <= 0 || len(samples)%channels != 0 {
		return nil, ErrUnanalysable
	}
	rt, cm, err := compile()
	if err != nil {
		return nil, err
	}
	stdin := make([]byte, 4*len(samples))
	for i, s := range samples {
		binary.LittleEndian.PutUint32(stdin[4*i:], math.Float32bits(s))
	}
	var stdout bytes.Buffer
	var diag tail
	cfg := wazero.NewModuleConfig().
		WithName("").
		WithArgs("oscillux-sonic", "vector-v1",
			"--rate", strconv.Itoa(sampleRate),
			"--channels", strconv.Itoa(channels)).
		WithStdin(ctxReader{ctx, bytes.NewReader(stdin)}).
		WithStdout(&stdout).
		WithStderr(&diag)
	mod, err := rt.InstantiateModule(ctx, cm, cfg)
	if mod != nil {
		_ = mod.Close(context.Background())
	}
	var exit *sys.ExitError
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.As(err, &exit) && exit.ExitCode() == exitUnanalysable:
		return nil, ErrUnanalysable
	case errors.As(err, &exit) && exit.ExitCode() != 0:
		return nil, fmt.Errorf("sonicwasm: analyser exited %d: %s", exit.ExitCode(), diag.b)
	case err != nil && !errors.As(err, &exit):
		return nil, fmt.Errorf("sonicwasm: %w", err)
	}
	return decode(stdout.Bytes())
}

// decode reads one vector-v1 record: Dims little-endian binary32 values.
func decode(record []byte) ([]float32, error) {
	if len(record) != 4*Dims {
		return nil, fmt.Errorf("sonicwasm: record is %d bytes, want %d", len(record), 4*Dims)
	}
	out := make([]float32, Dims)
	for i := range out {
		v := math.Float32frombits(binary.LittleEndian.Uint32(record[4*i:]))
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, fmt.Errorf("sonicwasm: value %d is not finite", i)
		}
		out[i] = v
	}
	return out, nil
}
