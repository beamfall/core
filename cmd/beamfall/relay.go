package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/remoteaccess"
	"github.com/beamfall/core/internal/store"
)

const relayHelp = `Usage: beamfall relay <command>

Connect this server to a self-hosted relay. Stop the server before connecting
or disconnecting, then start it again.

Commands:
  connect FILE           save the connection file the relay's setup tool made;
                         use - to read the file or its one-line code from stdin
  status                 print the saved relay and hostname
  disconnect             remove the saved connection
  certificate-request    print a certificate signing request for the relay
                         hostname, for browsers, Cast and the Android app

Each command takes --data-dir (default: BEAMFALL_DATA_DIR).
`

// relayCheckTimeout bounds the trial sign-in, including the automatic
// transport's fallback from QUIC to TLS/TCP.
const relayCheckTimeout = 20 * time.Second

func relayCommand(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	if helpArg(args) {
		_, err := fmt.Fprint(stdout, relayHelp)
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("relay subcommand is required\n\n%s", relayHelp)
	}
	command, args := args[0], args[1:] //nolint:gosec // an empty args returned above
	dataDir := config.Default().DataDir
	if value := os.Getenv("BEAMFALL_DATA_DIR"); value != "" {
		dataDir = value
	}
	fs := commandFlagSet("beamfall relay "+command, stdout)
	fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
	var (
		replace, noCheck bool
		hostname         string
		wantArgs         int
	)
	switch command {
	case "connect":
		fs.BoolVar(&replace, "replace", false, "replace a different relay connection or relay token")
		fs.BoolVar(&noCheck, "no-check", false, "save without signing in to the relay first")
		wantArgs = 1
	case "certificate-request":
		fs.StringVar(&hostname, "hostname", "", "relay hostname (default: the saved connection's)")
	case "status", "disconnect":
	default:
		// Not quoted: it could be a pasted connection code.
		return fmt.Errorf("unknown relay subcommand\n\n%s", relayHelp)
	}
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != wantArgs {
		if wantArgs == 1 {
			return errors.New("give one connection file after any flags, or - to read it from stdin")
		}
		return fmt.Errorf("beamfall relay %s takes no arguments, only flags", command)
	}
	switch command {
	case "connect":
		return relayConnect(ctx, dataDir, fs.Arg(0), stdin, stdout, replace, noCheck)
	case "status":
		return relayStatus(ctx, dataDir, stdout)
	case "disconnect":
		return relayDisconnect(ctx, dataDir, stdout)
	default:
		return relayCertificateRequest(ctx, dataDir, hostname, stdout)
	}
}

func relayConnect(ctx context.Context, dataDir, source string, stdin io.Reader, stdout io.Writer, replace, noCheck bool) error {
	if os.Getenv("BEAMFALL_RELAY_ENDPOINT") != "" {
		return errors.New("BEAMFALL_RELAY_ENDPOINT is set and takes priority over a saved connection; remove the BEAMFALL_RELAY_ settings, then run this command again")
	}
	if os.Getenv("BEAMFALL_RELAY_CA") != "" {
		return errors.New("BEAMFALL_RELAY_CA is set, but a saved connection has its own certificate authority; remove that setting, then run this command again")
	}
	connection, err := readRelayConnection(source, stdin)
	if err != nil {
		return err
	}
	if host := os.Getenv("BEAMFALL_RELAY_PUBLIC_HOST"); host != "" && !strings.EqualFold(host, connection.Hostname) {
		return fmt.Errorf("BEAMFALL_RELAY_PUBLIC_HOST is set to %s, but this connection is for %s; remove that setting, then run this command again", host, connection.Hostname)
	}
	release, err := lockRelayDataDir(ctx, dataDir)
	if err != nil {
		return err
	}
	defer release()
	if !replace {
		if err := config.CheckRelayConnectionReplace(dataDir, connection); errors.Is(err, config.ErrRelayConnectionExists) {
			return fmt.Errorf("%w. If its settings are in the environment or flags the server starts with, remove those BEAMFALL_RELAY_ settings first. Then add --replace to use this connection instead", err)
		} else if err != nil {
			return err
		}
	}
	previous, _, _ := config.LoadSavedRelay(dataDir) // empty when there is none or it is damaged
	staged, err := config.StageRelayConnection(dataDir, connection)
	if err != nil {
		return err
	}
	defer staged.Discard()
	if !noCheck {
		if err := checkRelay(ctx, staged); err != nil {
			return fmt.Errorf("nothing was saved, because the relay did not accept this server: %w\n\nIf you just registered this server, wait a few seconds and try again. Otherwise run `beamfall-relay check` on the relay\nand make sure its firewall allows the port in %s.\nTo save the connection anyway, add --no-check", err, connection.Endpoint)
		}
		_, _ = fmt.Fprintf(stdout, "The relay at %s accepted this server.\n", connection.Endpoint)
	}
	if err := staged.Commit(); err != nil {
		return err
	}
	if previous.Hostname != "" && previous.Hostname != connection.Hostname {
		_, _ = fmt.Fprintf(stdout, "The hostname changed from %s. If the server uses a relay certificate (BEAMFALL_RELAY_TLS_BUNDLE), it was issued for the old name: replace it with one for %s, or remove the setting.\n", previous.Hostname, connection.Hostname)
	}
	_, err = fmt.Fprintf(stdout, "Saved. Start Beamfall; the Console reports when it is connected as %s.\nBrowsers, Cast and Android playback also need a public certificate: see `beamfall relay certificate-request --help`.\nDelete the connection file: it holds this server's relay secret.\n", connection.Hostname)
	return err
}

func readRelayConnection(source string, stdin io.Reader) (config.RelayConnection, error) {
	if source != "-" {
		f, err := os.Open(source) // #nosec G304 G703 -- the file the operator named
		if err != nil {
			// The path is not repeated: it could be a pasted connection.
			if strings.HasPrefix(source, "beamfall-relay-") || strings.HasPrefix(strings.TrimSpace(source), "{") {
				return config.RelayConnection{}, errors.New("do not put the connection on the command line, where other programs can see it; save it in a file and name the file, or pipe it to `beamfall relay connect -`")
			}
			var pathErr *os.PathError
			if errors.As(err, &pathErr) {
				err = pathErr.Err
			}
			return config.RelayConnection{}, fmt.Errorf("cannot open the connection file: %w", err)
		}
		defer func() { _ = f.Close() }()
		stdin = f
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, config.MaxRelayConnectionBytes+1))
	if err != nil {
		return config.RelayConnection{}, fmt.Errorf("read the relay connection: %w", err)
	}
	if len(raw) > config.MaxRelayConnectionBytes {
		return config.RelayConnection{}, errors.New("this file is too large to be a relay connection")
	}
	return config.ParseRelayConnection(raw)
}

// checkRelay signs in to the relay once with the staged connection. The server
// is stopped, so this replaces no live session of its own.
func checkRelay(ctx context.Context, staged *config.StagedRelay) error {
	relay, secretDir := staged.Config()
	client, err := remoteaccess.NewRelayClient(config.RemoteAccessConfig{Relay: relay}, secretDir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, relayCheckTimeout)
	defer cancel()
	session, err := client.Connect(ctx)
	if err != nil {
		return err
	}
	_ = session.Close()
	return nil
}

func relayStatus(ctx context.Context, dataDir string, stdout io.Writer) error {
	if err := store.RequireExistingDataDir(ctx, dataDir); err != nil {
		return err
	}
	if endpoint := os.Getenv("BEAMFALL_RELAY_ENDPOINT"); endpoint != "" {
		_, err := fmt.Fprintf(stdout, "Relay: %s (from BEAMFALL_RELAY_ENDPOINT, which takes priority over a saved connection)\n", endpoint)
		return err
	}
	saved, found, err := config.LoadSavedRelay(dataDir)
	if err != nil {
		return err
	}
	if !found {
		_, err = fmt.Fprintln(stdout, "No relay connection is saved.")
		return err
	}
	_, err = fmt.Fprintf(stdout, "Relay:    %s\nHostname: %s\nThe Console reports whether the running server is connected.\n", saved.Endpoint, saved.Hostname)
	return err
}

func relayDisconnect(ctx context.Context, dataDir string, stdout io.Writer) error {
	release, err := lockRelayDataDir(ctx, dataDir)
	if err != nil {
		return err
	}
	defer release()
	removed, err := config.RemoveSavedRelay(dataDir)
	if err != nil {
		return err
	}
	if !removed {
		_, err = fmt.Fprintln(stdout, "No relay connection is saved.")
		return err
	}
	_, err = fmt.Fprintln(stdout, "Removed the relay connection. On the relay, run `beamfall-relay remove-server` so its secret stops working.\nIf the server starts with BEAMFALL_RELAY_TLS_BUNDLE or --relay-tls-bundle, remove that setting too, or it will not start.")
	return err
}

func relayCertificateRequest(ctx context.Context, dataDir, hostname string, stdout io.Writer) error {
	if err := store.RequireExistingDataDir(ctx, dataDir); err != nil {
		return err
	}
	if hostname == "" && os.Getenv("BEAMFALL_RELAY_ENDPOINT") != "" {
		// A configured relay takes priority over the saved connection.
		hostname = os.Getenv("BEAMFALL_RELAY_PUBLIC_HOST")
		if hostname == "" {
			return errors.New("BEAMFALL_RELAY_ENDPOINT is set without BEAMFALL_RELAY_PUBLIC_HOST; name the relay hostname with --hostname")
		}
	}
	if hostname == "" {
		saved, found, err := config.LoadSavedRelay(dataDir)
		if err != nil {
			return err
		}
		if !found {
			return errors.New("no relay connection is saved; name the relay hostname with --hostname")
		}
		hostname = saved.Hostname
	}
	hostname = strings.ToLower(hostname)
	if err := config.ValidateRelayHostname(hostname); err != nil {
		return fmt.Errorf("--hostname %w", err)
	}
	request, err := remoteaccess.RelayCertificateRequest(filepath.Join(dataDir, "tls"), hostname)
	if err != nil {
		return err
	}
	_, err = stdout.Write(request)
	return err
}

// lockRelayDataDir takes the server lock of an existing data directory. It
// refuses root on another user's directory: the server could not read the
// files the command would leave.
func lockRelayDataDir(ctx context.Context, dataDir string) (func(), error) {
	if err := refuseServerLock(dataDir); err != nil {
		return nil, err
	}
	if err := store.RequireExistingDataDir(ctx, dataDir); err != nil {
		return nil, err
	}
	if err := refuseRootOnForeignDir(os.Geteuid(), dataDir); err != nil {
		return nil, err
	}
	return lockOfflineDataDir(dataDir, false)
}
