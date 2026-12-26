//go:build linux

package encderiv

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCheckPeerAcceptsOwnSocketAndRefusesUnknown(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	conn, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = accepted.Close() }()

	peer := conn.LocalAddr().(*net.TCPAddr).AddrPort()
	server := ln.Addr().(*net.TCPAddr).AddrPort()
	if err := checkPeer(peer, server); err != nil {
		t.Fatalf("checkPeer refused this process's own socket: %v", err)
	}
	unknown := netip.AddrPortFrom(peer.Addr(), peer.Port()+1)
	if err := checkPeer(unknown, server); err == nil {
		t.Fatal("checkPeer accepted a socket that is not in the tables")
	}
}

// writeTable writes a /proc/net/tcp-shaped file.
func writeTable(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tcp")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCheckPeerTablesDistinguishesGoneFromForeign(t *testing.T) {
	requireLittleEndian(t)
	server := netip.MustParseAddrPort("127.0.0.1:8080")
	table := writeTable(t, procTableStates)
	missing := filepath.Join(t.TempDir(), "absent")
	for _, tc := range []struct {
		name   string
		tables []string
		euid   int
		peer   string
		want   error
	}{
		{"hung-up client (FIN_WAIT2, uid 0)", []string{table}, 1000, "127.0.0.1:50000", errPeerGone},
		{"hung-up client (TIME_WAIT, uid 0)", []string{table}, 1000, "127.0.0.1:50001", errPeerGone},
		{"client absent from every table", []string{table}, 1000, "127.0.0.1:50009", errPeerGone},
		{"own live socket", []string{table}, 1001, "127.0.0.1:50002", nil},
		{"foreign live socket", []string{table}, 1000, "127.0.0.1:50002", errForbidden},
		{"no table readable fails closed", []string{missing}, 1000, "127.0.0.1:50000", errForbidden},
		{"one table unreadable, client absent", []string{missing, table}, 1000, "127.0.0.1:50009", errPeerGone},
	} {
		got := checkPeerTables(tc.tables, tc.euid, netip.MustParseAddrPort(tc.peer), server)
		if !errors.Is(got, tc.want) || (tc.want == nil) != (got == nil) {
			t.Errorf("%s: checkPeerTables = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestCheckPeerUsesEffectiveUID: the table's owner is compared with the
// effective uid, which is what the server's file access is checked against.
func TestCheckPeerUsesEffectiveUID(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	conn, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = accepted.Close() }()
	peer := conn.LocalAddr().(*net.TCPAddr).AddrPort()
	server := ln.Addr().(*net.TCPAddr).AddrPort()
	if got := checkPeerTables(procSocketTables, os.Geteuid(), peer, server); got != nil {
		t.Fatalf("own socket refused: %v", got)
	}
	if got := checkPeerTables(procSocketTables, os.Geteuid()+1, peer, server); !errors.Is(got, errForbidden) {
		t.Fatalf("a socket of another user = %v, want errForbidden", got)
	}
}

// TestCheckPeerClosedClientIsGoneNotForeign: a client that closed its end
// before the check lingers in the table (FIN_WAIT2, uid 0) or is gone; either
// way it must not read as a foreign user's socket.
func TestCheckPeerClosedClientIsGoneNotForeign(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	conn, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = accepted.Close() }()
	peer := conn.LocalAddr().(*net.TCPAddr).AddrPort()
	server := ln.Addr().(*net.TCPAddr).AddrPort()
	_ = conn.Close() // the server end stays open, so the client lingers in FIN_WAIT2
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := checkPeer(peer, server)
		if errors.Is(got, errPeerGone) {
			return
		}
		if errors.Is(got, errForbidden) {
			t.Fatalf("a hung-up client of this user read as foreign: %v", got)
		}
		if time.Now().After(deadline) {
			t.Fatalf("checkPeer = %v, want errPeerGone once the client closed", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
