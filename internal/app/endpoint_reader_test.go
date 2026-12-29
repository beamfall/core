package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/apptest/testbinary"
	"github.com/beamfall/core/internal/apptest/testparallel"
)

// endpointReaderEnv makes the test binary an endpoint reader: it fetches the
// URL and writes the body to stdout.
const endpointReaderEnv = "APP_TEST_ENDPOINT_READER_URL"

var fixtureBinary, workerShim *testbinary.Binary

func TestMain(m *testing.M) {
	if url := os.Getenv(endpointReaderEnv); url != "" {
		os.Exit(readEndpointAsHelper(url))
	}
	testparallel.LimitSQLite()
	var env []string
	if runtime.GOOS == "linux" {
		env = []string{"CGO_ENABLED=0"}
	}
	fixtureBinary = testbinary.New("../integrationhost/testdata", "./fixtureworker", "fixture", env...)
	workerShim = testbinary.New(".", "../../cmd/beamfall", "beamfall")
	defer workerShim.Close()
	defer fixtureBinary.Close()
	m.Run()
}

// readEndpoint reads an encrypted-derivative endpoint the way FFmpeg does,
// from a child process: the endpoint serves only processes the server could
// have spawned (on macOS, its descendants), not the test process itself.
func readEndpoint(ctx context.Context, url string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$") // #nosec G204 G702 -- the test binary itself.
	cmd.Env = append(os.Environ(), endpointReaderEnv+"="+url)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("endpoint read: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func readEndpointAsHelper(url string) int {
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	resp, err := client.Get(url) // #nosec G107 G704 -- url is the parent test's loopback endpoint.
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.Copy(os.Stdout, resp.Body); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 4
	}
	return 0
}
