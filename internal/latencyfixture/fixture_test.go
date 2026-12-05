package latencyfixture

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image/color"
	"sync"
	"testing"
	"time"
)

func TestNominalCaptureAt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		frame uint32
		want  time.Duration
	}{
		{frame: 0, want: 0},
		{frame: 1, want: time.Second / FrameRate},
		{frame: 60, want: time.Second},
		{frame: MaxFrames - 1, want: time.Duration((int64(MaxFrames-1) * int64(time.Second)) / FrameRate)},
	}
	for _, test := range tests {
		got, err := NominalCaptureAt(test.frame)
		if err != nil || got != test.want {
			t.Fatalf("NominalCaptureAt(%d) = %v, %v; want %v", test.frame, got, err, test.want)
		}
	}
	if _, err := NominalCaptureAt(MaxFrames); err == nil {
		t.Fatal("NominalCaptureAt(MaxFrames) succeeded")
	}
}

func TestProducerDeterministicMarkerAndTrace(t *testing.T) {
	t.Parallel()
	first, err := NewProducer(2)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewProducer(2)
	if err != nil {
		t.Fatal(err)
	}
	input := AcceptedInput{
		Sequence:      41,
		InputCaptured: time.Millisecond,
		CoreReceived:  2 * time.Millisecond,
		GuestApplied:  3 * time.Millisecond,
	}
	if err := first.Accept(input); err != nil {
		t.Fatal(err)
	}
	if err := second.Accept(input); err != nil {
		t.Fatal(err)
	}

	firstFrame := make([]byte, FrameBytes)
	secondFrame := make([]byte, FrameBytes)
	firstTrace, err := first.Render(4*time.Millisecond, firstFrame)
	if err != nil {
		t.Fatal(err)
	}
	secondTrace, err := second.Render(4*time.Millisecond, secondFrame)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstFrame, secondFrame) || firstTrace != secondTrace {
		t.Fatal("identical producer inputs did not produce identical evidence")
	}
	marker, err := DecodeMarker(firstFrame)
	if err != nil {
		t.Fatal(err)
	}
	if marker != (Marker{Frame: 1, InputSequence: 41, HasInput: true}) {
		t.Fatalf("marker = %#v", marker)
	}
	if firstTrace != (FrameTrace{
		Frame:         1,
		InputSequence: 41,
		InputCaptured: time.Millisecond,
		CoreReceived:  2 * time.Millisecond,
		GuestApplied:  3 * time.Millisecond,
		FrameCaptured: 4 * time.Millisecond,
	}) {
		t.Fatalf("trace = %#v", firstTrace)
	}
}

func TestProducerGoldenEvidence(t *testing.T) {
	t.Parallel()
	producer, err := NewProducer(1)
	if err != nil {
		t.Fatal(err)
	}
	input := AcceptedInput{
		Sequence:      41,
		InputCaptured: time.Millisecond,
		CoreReceived:  2 * time.Millisecond,
		GuestApplied:  3 * time.Millisecond,
	}
	if err := producer.Accept(input); err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, FrameBytes)
	trace, err := producer.Render(4*time.Millisecond, frame)
	if err != nil {
		t.Fatal(err)
	}
	const want = "e3a9ee12dcb8236e42af0448ab3d6e3655b58b278eea5a9dc0e199a0c4969be1"
	if got := evidenceDigest(frame, trace); got != want {
		t.Fatalf("golden evidence digest = %s, want %s", got, want)
	}
}

func TestProducerRejectsReplayAndNonCausalTimeWithoutMutation(t *testing.T) {
	t.Parallel()
	producer, err := NewProducer(2)
	if err != nil {
		t.Fatal(err)
	}
	accepted := AcceptedInput{Sequence: 7, InputCaptured: 1, CoreReceived: 2, GuestApplied: 3}
	if err := producer.Accept(accepted); err != nil {
		t.Fatal(err)
	}
	for _, input := range []AcceptedInput{
		{Sequence: 7, InputCaptured: 4, CoreReceived: 4, GuestApplied: 4},
		{Sequence: 6, InputCaptured: 4, CoreReceived: 4, GuestApplied: 4},
		{Sequence: 8, InputCaptured: 5, CoreReceived: 4, GuestApplied: 6},
	} {
		if err := producer.Accept(input); err == nil {
			t.Fatalf("Accept(%#v) succeeded", input)
		}
	}
	frame := make([]byte, FrameBytes)
	trace, err := producer.Render(3, frame)
	if err != nil {
		t.Fatal(err)
	}
	if trace.InputSequence != 7 {
		t.Fatalf("input sequence = %d, want 7", trace.InputSequence)
	}
	if err := producer.Accept(AcceptedInput{Sequence: 8, InputCaptured: 0, CoreReceived: 1, GuestApplied: 2}); !errors.Is(err, ErrInvalidTimestamp) {
		t.Fatalf("backdated input error = %v", err)
	}
	if err := producer.Accept(AcceptedInput{Sequence: 8, InputCaptured: 4, CoreReceived: 5, GuestApplied: 6}); err != nil {
		t.Fatal(err)
	}
	before := append([]byte(nil), frame...)
	if _, err := producer.Render(5, frame); !errors.Is(err, ErrInvalidTimestamp) {
		t.Fatalf("Render before guest apply error = %v", err)
	}
	if !bytes.Equal(frame, before) || len(producer.Traces()) != 1 {
		t.Fatal("rejected render mutated evidence")
	}
}

func TestProducerCapacityAndBufferBounds(t *testing.T) {
	t.Parallel()
	for _, capacity := range []int{0, -1, MaxFrames + 1} {
		if _, err := NewProducer(capacity); err == nil {
			t.Fatalf("NewProducer(%d) succeeded", capacity)
		}
	}
	producer, err := NewProducer(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{0, 1, FrameBytes - 1, FrameBytes + 1} {
		buffer := make([]byte, size)
		if _, err := producer.Render(0, buffer); !errors.Is(err, ErrInvalidBuffer) {
			t.Fatalf("buffer size %d error = %v", size, err)
		}
		if _, err := DecodeMarker(buffer); !errors.Is(err, ErrInvalidBuffer) {
			t.Fatalf("DecodeMarker buffer size %d error = %v", size, err)
		}
	}
	frame := make([]byte, FrameBytes)
	if _, err := producer.Render(0, frame); err != nil {
		t.Fatal(err)
	}
	before := append([]byte(nil), frame...)
	if _, err := producer.Render(time.Second/FrameRate, frame); !errors.Is(err, ErrCapacity) {
		t.Fatalf("capacity error = %v", err)
	}
	if !bytes.Equal(frame, before) || len(producer.Traces()) != 1 {
		t.Fatal("capacity failure mutated frame or trace")
	}
	traces := producer.Traces()
	traces[0].Frame = 99
	if producer.Traces()[0].Frame != 1 {
		t.Fatal("caller mutated retained trace")
	}
}

func TestMarkerRejectsCorruption(t *testing.T) {
	t.Parallel()
	producer, err := NewProducer(1)
	if err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, FrameBytes)
	if _, err := producer.Render(0, frame); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeMarker(frame); err != nil {
		t.Fatal(err)
	}
	// Flip the complete final checksum bit cell. The decoder averages each cell
	// so isolated codec noise cannot change a bit.
	bit := markerColumns*markerRows - 1
	column := bit % markerColumns
	row := bit / markerColumns
	rgba := rgbaFrame(frame)
	for y := row * markerCell; y < (row+1)*markerCell; y++ {
		for x := column * markerCell; x < (column+1)*markerCell; x++ {
			pixel := rgba.RGBAAt(x, y)
			rgba.SetRGBA(x, y, color.RGBA{R: 255 - pixel.R, G: 255 - pixel.G, B: 255 - pixel.B, A: 0xff})
		}
	}
	if _, err := DecodeMarker(frame); !errors.Is(err, ErrInvalidMarker) {
		t.Fatalf("corrupt marker error = %v", err)
	}
}

func TestMarkerFrameBoundaries(t *testing.T) {
	t.Parallel()
	frame := make([]byte, FrameBytes)
	rgba := rgbaFrame(frame)
	for _, test := range []struct {
		name    string
		frame   uint32
		wantErr bool
	}{
		{name: "maximum", frame: MaxFrames},
		{name: "above maximum", frame: MaxFrames + 1, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			drawMarker(&rgba, encodeMarker(Marker{Frame: test.frame}))
			marker, err := DecodeMarker(frame)
			if test.wantErr {
				if !errors.Is(err, ErrInvalidMarker) {
					t.Fatalf("DecodeMarker frame %d error = %v", test.frame, err)
				}
				return
			}
			if err != nil || marker.Frame != test.frame {
				t.Fatalf("DecodeMarker frame %d = %#v, %v", test.frame, marker, err)
			}
		})
	}
}

func TestMarkerToleratesBoundedPixelNoise(t *testing.T) {
	t.Parallel()
	producer, err := NewProducer(1)
	if err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, FrameBytes)
	if err := producer.Accept(AcceptedInput{Sequence: 9, InputCaptured: 1, CoreReceived: 2, GuestApplied: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := producer.Render(4, frame); err != nil {
		t.Fatal(err)
	}
	want, err := DecodeMarker(frame)
	if err != nil {
		t.Fatal(err)
	}
	rgba := rgbaFrame(frame)
	for y := 0; y < markerRows*markerCell; y++ {
		for x := 0; x < markerColumns*markerCell; x++ {
			pixel := rgba.RGBAAt(x, y)
			value := uint8(96)
			if pixel.R >= 128 {
				value = 160
			}
			rgba.SetRGBA(x, y, color.RGBA{R: value, G: value, B: value, A: 0xff})
		}
	}
	if got, err := DecodeMarker(frame); err != nil || got != want {
		t.Fatalf("DecodeMarker noisy frame = %#v, %v; want %#v", got, err, want)
	}
}

func TestProducerConcurrentTraceReads(t *testing.T) {
	producer, err := NewProducer(64)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	errCh := make(chan error, 8)
	var readers sync.WaitGroup
	for range 8 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			<-start
			for range 128 {
				traces := producer.Traces()
				for i, trace := range traces {
					if trace.Frame != uint32(i+1) {
						errCh <- errors.New("concurrent trace snapshot is out of order")
						return
					}
				}
			}
		}()
	}
	close(start)
	frame := make([]byte, FrameBytes)
	for frameIndex := range uint32(64) {
		captureAt, err := NominalCaptureAt(frameIndex)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := producer.Render(captureAt, frame); err != nil {
			t.Fatal(err)
		}
	}
	readers.Wait()
	select {
	case err := <-errCh:
		t.Fatal(err)
	default:
	}
	traces := producer.Traces()
	if len(traces) != 64 || traces[63].Frame != 64 {
		t.Fatalf("final traces = %d, last = %#v", len(traces), traces[len(traces)-1])
	}
}

func TestFrameBeforeAnyInputHasNoSensitiveIdentity(t *testing.T) {
	t.Parallel()
	producer, err := NewProducer(1)
	if err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, FrameBytes)
	trace, err := producer.Render(0, frame)
	if err != nil {
		t.Fatal(err)
	}
	marker, err := DecodeMarker(frame)
	if err != nil {
		t.Fatal(err)
	}
	if marker.HasInput || marker.InputSequence != 0 || trace.InputSequence != 0 {
		t.Fatalf("unexpected input identity: marker=%#v trace=%#v", marker, trace)
	}
}

func BenchmarkRender720p(b *testing.B) {
	frame := make([]byte, FrameBytes)
	for rendered := 0; rendered < b.N; {
		batch := min(b.N-rendered, MaxFrames)
		producer, err := NewProducer(batch)
		if err != nil {
			b.Fatal(err)
		}
		for frameIndex := 0; frameIndex < batch; frameIndex++ {
			captureAt, err := NominalCaptureAt(uint32(frameIndex))
			if err != nil {
				b.Fatal(err)
			}
			if _, err := producer.Render(captureAt, frame); err != nil {
				b.Fatal(err)
			}
		}
		rendered += batch
	}
}

func evidenceDigest(frame []byte, trace FrameTrace) string {
	hash := sha256.New()
	_, _ = hash.Write(frame)
	var encoded [40]byte
	binary.BigEndian.PutUint32(encoded[0:4], trace.Frame)
	binary.BigEndian.PutUint32(encoded[4:8], trace.InputSequence)
	binary.BigEndian.PutUint64(encoded[8:16], uint64(trace.InputCaptured))
	binary.BigEndian.PutUint64(encoded[16:24], uint64(trace.CoreReceived))
	binary.BigEndian.PutUint64(encoded[24:32], uint64(trace.GuestApplied))
	binary.BigEndian.PutUint64(encoded[32:40], uint64(trace.FrameCaptured))
	_, _ = hash.Write(encoded[:])
	return hex.EncodeToString(hash.Sum(nil))
}
