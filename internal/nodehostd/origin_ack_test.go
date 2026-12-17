package nodehostd

import (
	"context"
	"errors"
	"github.com/hashicorp/yamux"
	"net"
	"testing"
	"time"
)

type lostIndexAck struct {
	net.Conn
	dropped bool
}

func (c *lostIndexAck) Write([]byte) (int, error) {
	c.dropped = true
	return 0, errors.New("dropped acknowledgement")
}

func TestOriginLostIndexAck(t *testing.T) {
	left, right := net.Pipe()
	main, err := yamux.Server(left, muxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer main.Close()
	worker, err := yamux.Client(right, muxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	commits := 0
	h := Hub{Import: func(_ context.Context, id, build string, batch []Item) error {
		if id != "bound" || build != "approved" || len(batch) != 0 {
			return ErrOffline
		}
		commits++
		return nil
	}}
	p := &peer{session: main, build: "approved", current: func() bool { return true }}
	done := make(chan bool, 1)
	go func() {
		for i := 0; i < 3; i++ {
			conn, e := main.Accept()
			if e != nil {
				done <- false
				return
			}
			var ok bool
			if i == 1 {
				broken := &lostIndexAck{Conn: conn}
				ok = !h.receiveIndex(broken, "bound", p) && broken.dropped
			} else {
				ok = h.receiveIndex(conn, "bound", p)
			}
			_ = conn.Close()
			if !ok {
				done <- false
				return
			}
		}
		done <- true
	}()
	for _, token := range []string{"first", "replacement"} {
		stream, e := worker.Open()
		if e != nil {
			t.Fatal(e)
		}
		e = pushIndex(stream, nil, token)
		_ = stream.Close()
		if (token == "first") != (e == nil) {
			t.Fatal("unexpected index result", token, e)
		}
	}
	committed, known := indexStatus(worker, "replacement")
	select {
	case ok := <-done:
		if !ok || !known || !committed || commits != 2 {
			t.Fatal("failed to recover committed replacement", ok, known, committed, commits)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("refresh stalled")
	}
}
