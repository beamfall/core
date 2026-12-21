// Command fixtureworker is a minimal Integration Worker used only by
// internal/integrationhost tests to prove out-of-process isolation (ADR-0058).
// It connects to the Host API over the unix-domain socket named by
// --host-api-socket, presents the capability token read from fd3, then performs
// the single Host API request named by --probe and prints the response (or the
// error) to stdout. It has NO access to a database, admin token, GraphQL
// endpoint, or raw filesystem beyond what it is given — exactly the isolation
// the supervisor enforces.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

const maxFrameBytes = 1 << 20

func main() {
	socket := flag.String("host-api-socket", "", "Host API unix-domain socket path")
	probe := flag.String("probe", "read-catalog", "Host API method to invoke")
	isolationSecret := flag.String("isolation-secret", "", "test-only forbidden file probe")
	isolationNetwork := flag.Bool("isolation-network", false, "test-only raw network probe")
	flag.Parse()
	if *isolationSecret != "" || *isolationNetwork {
		runIsolationProbe(*isolationSecret, *isolationNetwork)
		return
	}

	// The capability token arrives on fd3 (the first ExtraFile). Read it to EOF.
	tokenFile := os.NewFile(3, "capability-token")
	if tokenFile == nil {
		fmt.Println("ERR: no capability token fd")
		os.Exit(2)
	}
	tokenBytes, err := io.ReadAll(tokenFile)
	if err != nil {
		fmt.Printf("ERR: read token: %v\n", err)
		os.Exit(2)
	}

	conn, err := net.Dial("unix", *socket)
	if err != nil {
		fmt.Printf("ERR: dial: %v\n", err)
		os.Exit(2)
	}
	defer func() { _ = conn.Close() }()

	if err := negotiateWorker(conn, string(tokenBytes), 5*time.Second); err != nil {
		fmt.Printf("ERR: handshake rejected: %v\n", err)
		os.Exit(2)
	}

	// One request named by --probe.
	if err := writeFrame(conn, mustJSON(map[string]any{"method": *probe, "ref": "api-key", "limit": 50})); err != nil {
		fmt.Printf("ERR: request write: %v\n", err)
		os.Exit(2)
	}
	resp, err := readFrame(conn)
	if err != nil {
		fmt.Printf("ERR: response read: %v\n", err)
		os.Exit(2)
	}
	fmt.Printf("RESP: %s\n", string(resp))
}

// negotiateWorker deliberately implements the fixture's tiny v2 handshake
// locally. Importing Core's integrationhost client helper would also link its
// server-side Store/SQLite dependency closure into the supposedly isolated
// worker. Besides weakening the isolation proof, that large initializer can
// intermittently fail to start beneath the worker's intentional 1 GiB
// address-space ceiling before the Host API is reached.
func negotiateWorker(conn net.Conn, token string, timeout time.Duration) error {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	defer func() { _ = conn.SetDeadline(time.Time{}) }()
	if err := writeFrame(conn, mustJSON(map[string]any{
		"token": token, "minVersion": 1, "maxVersion": 2,
	})); err != nil {
		return err
	}
	raw, err := readFrame(conn)
	if err != nil {
		return err
	}
	return validateNegotiationResponse(raw)
}

func validateNegotiationResponse(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return fmt.Errorf("invalid negotiation response")
	}
	seen := map[string]bool{}
	selectedVersion := 0
	var capabilities []string
	var rejected string
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("invalid negotiation response: %w", err)
		}
		key, ok := keyToken.(string)
		if !ok || seen[key] {
			return fmt.Errorf("invalid negotiation response key")
		}
		seen[key] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return fmt.Errorf("invalid negotiation response: %w", err)
		}
		switch key {
		case "selectedVersion":
			if err := json.Unmarshal(value, &selectedVersion); err != nil {
				return fmt.Errorf("invalid selected version: %w", err)
			}
		case "capabilities":
			if bytes.Equal(value, []byte("null")) {
				return fmt.Errorf("capabilities must be an array")
			}
			if err := json.Unmarshal(value, &capabilities); err != nil {
				return fmt.Errorf("invalid capabilities: %w", err)
			}
		case "error":
			if err := json.Unmarshal(value, &rejected); err != nil {
				return fmt.Errorf("invalid negotiation error: %w", err)
			}
		}
	}
	if _, err := decoder.Token(); err != nil {
		return fmt.Errorf("invalid negotiation response: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("trailing negotiation response data")
	}
	if rejected != "" {
		if seen["selectedVersion"] || seen["capabilities"] {
			return fmt.Errorf("ambiguous negotiation response")
		}
		return fmt.Errorf("host rejected negotiation: %s", rejected)
	}
	if !seen["selectedVersion"] || !seen["capabilities"] {
		return fmt.Errorf("incomplete negotiation response")
	}
	if selectedVersion < 1 || selectedVersion > 2 {
		return fmt.Errorf("unsupported selected version %d", selectedVersion)
	}
	if len(capabilities) != 0 {
		return fmt.Errorf("host selected unoffered capabilities")
	}
	return nil
}

func runIsolationProbe(secretPath string, networkProbe bool) {
	if secretPath != "" {
		if _, err := os.ReadFile(secretPath); err == nil { //nolint:gosec // test fixture deliberately probes the path the isolation test supplies
			fmt.Println("BREACH: unrelated secret was readable")
			os.Exit(1)
		}
	}
	if networkProbe {
		conn, err := net.DialTimeout("tcp", "1.1.1.1:443", 250*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			fmt.Println("BREACH: raw network connection succeeded")
			os.Exit(1)
		}
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func writeFrame(conn net.Conn, payload []byte) error {
	if len(payload) > maxFrameBytes {
		return fmt.Errorf("frame too large: %d", len(payload))
	}
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	if _, err := conn.Write(lenBuf[:]); err != nil {
		return err
	}
	_, err := conn.Write(payload)
	return err
}

func readFrame(conn net.Conn) ([]byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(lenBuf[:])
	if n == 0 || n > maxFrameBytes {
		return nil, fmt.Errorf("frame length %d out of range", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return nil, err
	}
	return buf, nil
}
