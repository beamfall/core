//go:build darwin

package encderiv

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// fakeProcs describes a process tree and the sockets each process holds.
type fakeProcs struct {
	kids     map[int][]int
	socks    map[int][]sockAddrs
	kidsErr  map[int]error
	sockErr  map[int]error
	readKids []int
}

func (f *fakeProcs) children(pid int) ([]int, error) {
	f.readKids = append(f.readKids, pid)
	if err := f.kidsErr[pid]; err != nil {
		return nil, err
	}
	return f.kids[pid], nil
}

func (f *fakeProcs) sockets(pid int) ([]sockAddrs, error) {
	if err := f.sockErr[pid]; err != nil {
		return nil, err
	}
	return f.socks[pid], nil
}

func TestCheckPeerDarwinAcceptsOnlyDescendants(t *testing.T) {
	peer := netip.MustParseAddrPort("127.0.0.1:50000")
	server := netip.MustParseAddrPort("127.0.0.1:40000")
	conn := sockAddrs{local: peer, remote: server}
	other := sockAddrs{local: netip.MustParseAddrPort("127.0.0.1:50001"), remote: server}
	boom := errors.New("lookup failed")
	cases := []struct {
		name  string
		procs fakeProcs
		ok    bool
	}{
		{"child", fakeProcs{kids: map[int][]int{1: {2}}, socks: map[int][]sockAddrs{2: {conn}}}, true},
		{"grandchild under a wrapper", fakeProcs{kids: map[int][]int{1: {2}, 2: {3}}, socks: map[int][]sockAddrs{3: {conn}}}, true},
		{"held by a process the server did not start", fakeProcs{kids: map[int][]int{1: {2}}, socks: map[int][]sockAddrs{2: {other}, 9: {conn}}}, false},
		{"the server's own socket", fakeProcs{socks: map[int][]sockAddrs{1: {conn}}}, false},
		{"server's children cannot be read", fakeProcs{kidsErr: map[int]error{1: boom}, socks: map[int][]sockAddrs{2: {conn}}}, false},
		{"child's sockets cannot be read", fakeProcs{kids: map[int][]int{1: {2}}, sockErr: map[int]error{2: boom}}, false},
		{"unreadable sibling is skipped", fakeProcs{kids: map[int][]int{1: {2, 3}}, sockErr: map[int]error{2: boom}, socks: map[int][]sockAddrs{3: {conn}}}, true},
	}
	for _, c := range cases {
		err := checkPeerIn(&c.procs, 1, peer, server)
		if c.ok && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
		if !c.ok && !errors.Is(err, errForbidden) {
			t.Errorf("%s: err = %v, want errForbidden", c.name, err)
		}
	}
}

func TestCheckPeerDarwinBoundsTheWalk(t *testing.T) {
	procs := fakeProcs{kids: map[int][]int{}}
	for p := 1; p < 1000; p++ {
		procs.kids[p] = []int{p + 1}
	}
	peer := netip.MustParseAddrPort("127.0.0.1:50000")
	procs.socks = map[int][]sockAddrs{1000: {{local: peer, remote: netip.MustParseAddrPort("127.0.0.1:40000")}}}
	if err := checkPeerIn(&procs, 1, peer, netip.MustParseAddrPort("127.0.0.1:40000")); !errors.Is(err, errForbidden) {
		t.Fatalf("socket past the walk bound: err = %v, want errForbidden", err)
	}
	if len(procs.readKids) > maxPeerProcs+1 {
		t.Fatalf("read %d processes' children, want at most %d", len(procs.readKids), maxPeerProcs+1)
	}
}

const peerHelperEnv = "ENCDERIV_PEER_HELPER_ADDR"

// TestMain lets the test binary act as a child that holds a connection.
func TestMain(m *testing.M) {
	if addr := os.Getenv(peerHelperEnv); addr != "" {
		conn, err := net.Dial("tcp", addr) // #nosec G704 -- addr is the parent test's loopback listener.
		if err != nil {
			os.Exit(2)
		}
		fmt.Println(conn.LocalAddr().String())
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		_ = conn.Close()
		os.Exit(0)
	}
	// Most tests here run their transcoder in-process, so its sockets are
	// this process's own, not a descendant's: accept those as well. Real
	// FFmpeg runs as a child and still passes the descendant check.
	defaultPeer = func(peer, server netip.AddrPort) error {
		if err := checkPeer(peer, server); err == nil {
			return nil
		}
		want := sockAddrs{local: netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port()), remote: server}
		socks, err := darwinProcs{}.sockets(os.Getpid())
		if err != nil {
			return errForbidden
		}
		for _, s := range socks {
			if s == want {
				return nil
			}
		}
		return errForbidden
	}
	os.Exit(m.Run())
}

// TestCheckPeerDarwinReadsRealProcesses checks the proc_info layouts against
// the running kernel: a child's connection is accepted and this process's
// own connection, which no descendant holds, is refused.
func TestCheckPeerDarwinReadsRealProcesses(t *testing.T) {
	for _, network := range []string{"tcp4", "tcp6"} {
		host := map[string]string{"tcp4": "127.0.0.1:0", "tcp6": "[::1]:0"}[network]
		ln, err := net.Listen(network, host)
		if err != nil {
			t.Fatal(err)
		}
		server := ln.Addr().(*net.TCPAddr).AddrPort()

		cmd := exec.Command(os.Args[0], "-test.run=^$") // #nosec G204 G702 -- the test binary itself.
		cmd.Env = append(os.Environ(), peerHelperEnv+"="+server.String())
		stdin, _ := cmd.StdinPipe()
		stdout, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if err != nil {
			t.Fatalf("%s: helper: %v", network, err)
		}
		child := netip.MustParseAddrPort(strings.TrimSpace(line))
		accepted, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for err = checkPeer(child, server); err != nil && time.Now().Before(deadline); err = checkPeer(child, server) {
			time.Sleep(10 * time.Millisecond)
		}
		if err != nil {
			t.Errorf("%s: child's connection refused: %v", network, err)
		}

		own, err := net.Dial(network, server.String())
		if err != nil {
			t.Fatal(err)
		}
		ownAccepted, _ := ln.Accept()
		if err := checkPeer(own.LocalAddr().(*net.TCPAddr).AddrPort(), server); !errors.Is(err, errForbidden) {
			t.Errorf("%s: a connection no descendant holds: err = %v, want errForbidden", network, err)
		}

		_, _ = stdin.Write([]byte("\n"))
		_ = cmd.Wait()
		for _, c := range []net.Conn{own, ownAccepted, accepted} {
			if c != nil {
				_ = c.Close()
			}
		}
		_ = ln.Close()
	}
}
