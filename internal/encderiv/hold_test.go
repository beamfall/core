package encderiv

import (
	"errors"
	"io"
	"testing"
	"time"
)

// heldTimeout is the error a connection read returns at its deadline.
type heldTimeout struct{}

func (heldTimeout) Error() string   { return "i/o timeout" }
func (heldTimeout) Timeout() bool   { return true }
func (heldTimeout) Temporary() bool { return true }

// scriptedConn is an upload connection that answers reads from a script:
// each step either times out or returns its data. before runs ahead of a
// step, so a test can suspend or continue the endpoint inside a read.
type scriptedConn struct {
	steps     []scriptedRead
	deadlines int
}

type scriptedRead struct {
	before  func()
	timeout bool
	data    string
}

func (c *scriptedConn) Read(p []byte) (int, error) {
	if len(c.steps) == 0 {
		return 0, io.EOF
	}
	step := c.steps[0]
	c.steps = c.steps[1:]
	if step.before != nil {
		step.before()
	}
	if step.timeout {
		return 0, heldTimeout{}
	}
	return copy(p, step.data), nil
}

func (c *scriptedConn) SetReadDeadline(time.Time) error {
	c.deadlines++
	return nil
}

func heldBody(f *endpointFixture, conn *scriptedConn) *uploadBody {
	return &uploadBody{e: f.ep, src: conn, rc: conn, remaining: 64}
}

// TestUploadReadTimeoutFailsUnlessHeld: an upload that goes silent for the
// idle timeout is a stall and fails the body, as before (CORE-0022).
func TestUploadReadTimeoutFailsUnlessHeld(t *testing.T) {
	t.Parallel()
	f := newEndpointFixture(t, testPayload(8), 8, nil)
	conn := &scriptedConn{steps: []scriptedRead{{timeout: true}, {data: "late"}}}
	body := heldBody(f, conn)
	if _, err := body.Read(make([]byte, 8)); !isTimeout(err) {
		t.Fatalf("read error = %v, want the timeout", err)
	}
	if !isTimeout(body.err) {
		t.Fatalf("body error = %v, want the timeout kept", body.err)
	}
}

// TestUploadReadWaitsOutSuspendedEncoder: a stopped encoder sends nothing.
// Its upload's read times out again and again while the run is suspended,
// and then the data comes after Continue: the body reads it whole instead
// of failing the run (CORE-0022).
func TestUploadReadWaitsOutSuspendedEncoder(t *testing.T) {
	t.Parallel()
	f := newEndpointFixture(t, testPayload(8), 8, nil)
	f.ep.hold(true)
	conn := &scriptedConn{steps: []scriptedRead{
		{timeout: true},
		{timeout: true},
		{before: func() { f.ep.hold(false) }, timeout: true},
		{data: "segment"},
	}}
	body := heldBody(f, conn)
	got, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read error = %v", err)
	}
	if string(got) != "segment" {
		t.Fatalf("read %q, want %q", got, "segment")
	}
	if conn.deadlines < 4 {
		t.Fatalf("deadline armed %d times, want it rearmed for every read", conn.deadlines)
	}
	if err := f.ep.Err(); err != nil {
		t.Fatalf("endpoint error = %v", err)
	}
}

// TestUploadReadSurvivesSuspendInsideRead: the encoder is stopped part way
// through a read, which then times out after the endpoint was held: that
// timeout is the pause's, so the read goes on.
func TestUploadReadSurvivesSuspendInsideRead(t *testing.T) {
	t.Parallel()
	f := newEndpointFixture(t, testPayload(8), 8, nil)
	conn := &scriptedConn{steps: []scriptedRead{
		{before: func() { f.ep.hold(true); f.ep.hold(false) }, timeout: true},
		{data: "ok"},
	}}
	got, err := io.ReadAll(heldBody(f, conn))
	if err != nil || string(got) != "ok" {
		t.Fatalf("read %q, %v; want %q", got, err, "ok")
	}
}

// TestUploadReadStopsWhenRevokedWhileHeld: a hold never outlives the token.
func TestUploadReadStopsWhenRevokedWhileHeld(t *testing.T) {
	t.Parallel()
	f := newEndpointFixture(t, testPayload(8), 8, nil)
	f.ep.hold(true)
	conn := &scriptedConn{steps: []scriptedRead{
		{before: f.ep.Revoke, timeout: true},
		{data: "never"},
	}}
	if _, err := io.ReadAll(heldBody(f, conn)); !errors.Is(err, ErrRevoked) {
		t.Fatalf("read error = %v, want ErrRevoked", err)
	}
}

// TestHeldEndpointDoesNotExpireIdle: no upload while suspended, however long,
// expires the token or a slot wait; Continue restarts the idle clock, and
// silence past it after the encoder resumed still expires the run.
func TestHeldEndpointDoesNotExpireIdle(t *testing.T) {
	t.Parallel()
	f := newEndpointFixture(t, testPayload(8), 8, nil)
	idle := f.ep.idle
	f.ep.hold(true)
	f.clock.Advance(10 * idle)
	wait, err := f.ep.slotWait()
	if err != nil || wait <= 0 || wait > idle {
		t.Fatalf("held slotWait = %v, %v; want a recheck within %v", wait, err, idle)
	}
	if _, err := f.ep.enter(true); err != nil {
		t.Fatalf("held enter = %v", err)
	}
	f.ep.exit(true)

	f.ep.hold(true)
	f.clock.Advance(10 * idle)
	f.ep.hold(false)
	f.clock.Advance(idle / 2)
	if _, err := f.ep.enter(false); err != nil {
		t.Fatalf("enter half an idle timeout after Continue = %v", err)
	}
	f.ep.exit(false)

	f.clock.Advance(idle + time.Second)
	if _, err := f.ep.slotWait(); !errors.Is(err, ErrExpired) {
		t.Fatalf("slotWait past the idle timeout after Continue = %v, want ErrExpired", err)
	}
}

// TestProgressOnPrimaryRefreshesPairIdleClock: a hold on the primary rung
// that counts as progress must not let its pair rung idle-expire (CORE-4238).
func TestProgressOnPrimaryRefreshesPairIdleClock(t *testing.T) {
	t.Parallel()
	clock := time.Unix(1000, 0)
	open := Opener(func() (io.ReadSeekCloser, error) { return nil, errors.New("unused") })
	mk := func() *endpoint {
		return &endpoint{
			now: func() time.Time { return clock }, idle: time.Minute,
			deadline: clock.Add(time.Hour), lastSeen: clock, open: open,
		}
	}
	primary, pair := mk(), mk()
	pair.link, primary.sibling = primary, pair
	clock = clock.Add(2 * time.Minute)
	primary.progress()
	if _, err := pair.enter(false); err != nil {
		t.Fatalf("pair enter after primary progress = %v, want admitted", err)
	}
}
