// Package latencyfixture provides an offline synthetic source for
// interactive-session latency and safety conformance tests.
//
// The package has no server registration, transport, authorization, file,
// process, device, or clock dependency. The marker CRC detects accidental
// corruption only; it never authenticates a frame or input. AcceptedInput
// means only that the calling test harness already crossed the production
// authorization boundary; constructing one does not grant any production
// authority.
package latencyfixture

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"sync"
	"time"
)

const (
	Width         = 1280
	Height        = 720
	FrameRate     = 60
	BytesPerPixel = 4
	FrameBytes    = Width * Height * BytesPerPixel
	MaxFrames     = 10 * 60 * FrameRate

	markerColumns  = 16
	markerRows     = 8
	markerCell     = 8
	markerBytes    = markerColumns * markerRows / 8
	markerMagic    = uint16(0x4246) // "BF"
	markerVersion  = uint8(1)
	markerHasInput = uint8(1)
)

var (
	ErrCapacity         = errors.New("synthetic interactive trace capacity exhausted")
	ErrInvalidBuffer    = errors.New("synthetic interactive frame buffer has invalid size")
	ErrInvalidMarker    = errors.New("synthetic interactive frame marker is invalid")
	ErrInvalidTimestamp = errors.New("synthetic interactive timestamp is invalid")
	ErrSequence         = errors.New("synthetic interactive input sequence is not increasing")
)

// AcceptedInput is one synthetic controller state that a test harness has
// already authorized. All timestamps share the harness's injected monotonic
// origin; they are never wall-clock values.
type AcceptedInput struct {
	Sequence      uint32
	InputCaptured time.Duration
	CoreReceived  time.Duration
	GuestApplied  time.Duration
}

// FrameTrace correlates the latest accepted input with one captured frame.
// An InputSequence of zero means that no input preceded the frame.
type FrameTrace struct {
	Frame         uint32
	InputSequence uint32
	InputCaptured time.Duration
	CoreReceived  time.Duration
	GuestApplied  time.Duration
	FrameCaptured time.Duration
}

// Marker is the non-sensitive payload embedded visually in every frame. Its
// CRC is corruption evidence, not authentication or transport integrity.
type Marker struct {
	Frame         uint32
	InputSequence uint32
	HasInput      bool
}

// Producer renders deterministic fixed-size frames and retains a bounded trace.
// Its methods are safe for concurrent use. Each call is one serialized critical
// section so harnesses can read evidence while their event loop runs.
type Producer struct {
	mu          sync.Mutex
	traces      []FrameTrace
	capacity    int
	latest      AcceptedInput
	hasInput    bool
	lastFrameAt time.Duration
	nextFrame   uint32
}

// NewProducer creates a fixture with a declared trace capacity. Production
// session limits and grants deliberately do not live in this package.
func NewProducer(capacity int) (*Producer, error) {
	if capacity <= 0 || capacity > MaxFrames {
		return nil, fmt.Errorf("capacity must be from 1 to %d", MaxFrames)
	}
	return &Producer{
		traces:      make([]FrameTrace, 0, capacity),
		capacity:    capacity,
		lastFrameAt: -1,
	}, nil
}

// NominalCaptureAt returns the zero-based 60 fps capture timestamp without
// accumulating rounded frame intervals.
func NominalCaptureAt(frameIndex uint32) (time.Duration, error) {
	if frameIndex >= MaxFrames {
		return 0, fmt.Errorf("frame index must be below %d", MaxFrames)
	}
	return time.Duration((int64(frameIndex) * int64(time.Second)) / FrameRate), nil
}

// Accept applies one already-authorized synthetic input to the guest model.
func (p *Producer) Accept(input AcceptedInput) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if input.Sequence == 0 || (p.hasInput && input.Sequence <= p.latest.Sequence) {
		return ErrSequence
	}
	if input.InputCaptured < 0 || input.CoreReceived < input.InputCaptured || input.GuestApplied < input.CoreReceived {
		return ErrInvalidTimestamp
	}
	if p.hasInput && (input.InputCaptured < p.latest.InputCaptured ||
		input.CoreReceived < p.latest.CoreReceived || input.GuestApplied < p.latest.GuestApplied) {
		return ErrInvalidTimestamp
	}
	if p.nextFrame > 0 && input.GuestApplied < p.lastFrameAt {
		return ErrInvalidTimestamp
	}
	p.latest = input
	p.hasInput = true
	return nil
}

// Render writes one 1280x720 RGBA frame into dst and records its causal trace.
// It allocates no frame internally. All validation precedes the first write.
func (p *Producer) Render(frameCaptured time.Duration, dst []byte) (FrameTrace, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(dst) != FrameBytes {
		return FrameTrace{}, ErrInvalidBuffer
	}
	if len(p.traces) >= p.capacity {
		return FrameTrace{}, ErrCapacity
	}
	if frameCaptured < 0 || frameCaptured <= p.lastFrameAt {
		return FrameTrace{}, ErrInvalidTimestamp
	}
	if p.hasInput && frameCaptured < p.latest.GuestApplied {
		return FrameTrace{}, ErrInvalidTimestamp
	}

	frame := p.nextFrame + 1
	inputSequence := uint32(0)
	if p.hasInput {
		inputSequence = p.latest.Sequence
	}
	shade := byte(48 + (uint64(frame)*17+uint64(inputSequence)*37)%128)
	rgba := rgbaFrame(dst)
	draw.Draw(&rgba, rgba.Bounds(), &image.Uniform{C: color.RGBA{R: shade, G: shade, B: shade, A: 0xff}}, image.Point{}, draw.Src)
	drawMarker(&rgba, encodeMarker(Marker{
		Frame:         frame,
		InputSequence: inputSequence,
		HasInput:      p.hasInput,
	}))

	trace := FrameTrace{
		Frame:         frame,
		InputSequence: inputSequence,
		FrameCaptured: frameCaptured,
	}
	if p.hasInput {
		trace.InputCaptured = p.latest.InputCaptured
		trace.CoreReceived = p.latest.CoreReceived
		trace.GuestApplied = p.latest.GuestApplied
	}
	p.traces = append(p.traces, trace)
	p.lastFrameAt = frameCaptured
	p.nextFrame = frame
	return trace, nil
}

// Traces returns a copy so callers cannot mutate retained conformance evidence.
func (p *Producer) Traces() []FrameTrace {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]FrameTrace(nil), p.traces...)
}

// DecodeMarker reads the visual marker from a rendered RGBA frame. Its
// threshold sampling tolerates bounded pixel noise that does not cross the
// decision threshold. Actual codec round-trip behavior requires a separate
// transport/codec benchmark.
func DecodeMarker(frame []byte) (Marker, error) {
	if len(frame) != FrameBytes {
		return Marker{}, ErrInvalidBuffer
	}
	rgba := rgbaFrame(frame)
	var payload [markerBytes]byte
	for bit := 0; bit < markerColumns*markerRows; bit++ {
		column := bit % markerColumns
		row := bit / markerColumns
		var luma uint32
		for y := row * markerCell; y < (row+1)*markerCell; y++ {
			for x := column * markerCell; x < (column+1)*markerCell; x++ {
				pixel := rgba.RGBAAt(x, y)
				luma += uint32(pixel.R) + uint32(pixel.G) + uint32(pixel.B)
			}
		}
		if luma >= 128*3*markerCell*markerCell {
			payload[bit/8] |= 1 << (7 - uint(bit%8))
		}
	}
	if binary.BigEndian.Uint16(payload[0:2]) != markerMagic || payload[2] != markerVersion {
		return Marker{}, ErrInvalidMarker
	}
	flags := payload[3]
	if flags & ^markerHasInput != 0 {
		return Marker{}, ErrInvalidMarker
	}
	if crc32.ChecksumIEEE(payload[:12]) != binary.BigEndian.Uint32(payload[12:16]) {
		return Marker{}, ErrInvalidMarker
	}
	marker := Marker{
		Frame:         binary.BigEndian.Uint32(payload[4:8]),
		InputSequence: binary.BigEndian.Uint32(payload[8:12]),
		HasInput:      flags&markerHasInput != 0,
	}
	if marker.Frame == 0 || marker.Frame > MaxFrames || marker.HasInput != (marker.InputSequence != 0) {
		return Marker{}, ErrInvalidMarker
	}
	return marker, nil
}

func encodeMarker(marker Marker) [markerBytes]byte {
	var payload [markerBytes]byte
	binary.BigEndian.PutUint16(payload[0:2], markerMagic)
	payload[2] = markerVersion
	if marker.HasInput {
		payload[3] = markerHasInput
	}
	binary.BigEndian.PutUint32(payload[4:8], marker.Frame)
	binary.BigEndian.PutUint32(payload[8:12], marker.InputSequence)
	binary.BigEndian.PutUint32(payload[12:16], crc32.ChecksumIEEE(payload[:12]))
	return payload
}

func drawMarker(frame *image.RGBA, payload [markerBytes]byte) {
	for bit := 0; bit < markerColumns*markerRows; bit++ {
		value := byte(16)
		if payload[bit/8]&(1<<(7-uint(bit%8))) != 0 {
			value = 240
		}
		column := bit % markerColumns
		row := bit / markerColumns
		for y := row * markerCell; y < (row+1)*markerCell; y++ {
			for x := column * markerCell; x < (column+1)*markerCell; x++ {
				frame.SetRGBA(x, y, color.RGBA{R: value, G: value, B: value, A: 0xff})
			}
		}
	}
}

func rgbaFrame(frame []byte) image.RGBA {
	return image.RGBA{
		Pix:    frame,
		Stride: Width * BytesPerPixel,
		Rect:   image.Rect(0, 0, Width, Height),
	}
}
