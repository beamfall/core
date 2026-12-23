package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Restore the default signal disposition as soon as the first INT/TERM has
	// been delivered, so a second one terminates the process immediately
	// instead of being swallowed while the orderly shutdown is still running.
	// Without this an operator's only escape from a stalled shutdown is KILL.
	go func() {
		<-ctx.Done()
		stop()
	}()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	return runWithOutput(ctx, args, os.Stdout)
}

func runWithOutput(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return serve(ctx, nil)
	}

	switch args[0] {
	case "-h", "--help", "help":
		return helpCommand(stdout)
	case "--version", "version":
		return versionCommand(stdout)
	case "apply-config":
		return applyConfig(ctx, args[1:], os.Stdin, stdout)
	case "backup":
		return backup(ctx, args[1:], stdout)
	case "capabilities":
		return capabilitiesCommand(args[1:], stdout)
	case "export-config":
		return exportConfig(ctx, args[1:], stdout)
	case "ffmpeg-shim":
		// Internal FFmpeg hardening re-exec target; not an
		// operator command — dispatched by internal/ffmpeg, omitted from help.
		return ffmpegShim(ctx, args[1:])
	case "worker-shim":
		// Internal integration worker hardening re-exec target;
		// not an operator command — dispatched by internal/integrationhost, omitted from help.
		return workerShim(ctx, args[1:])
	case "local-inference-shim":
		// Internal local inference hardening re-exec target;
		// not an operator command — dispatched by internal/integrationhost, omitted from help.
		return localInferenceShim(ctx, args[1:])
	case "library":
		return libraryCommand(ctx, args[1:], stdout)
	case "mcp":
		return mcpCommand(ctx, args[1:], stdout)
	case "pairing-code":
		return pairingCodeCommand(ctx, args[1:], stdout)
	case "plugin":
		return pluginCommand(ctx, args[1:], stdout)
	case "plugin-server":
		return pluginServerCommand(ctx, args[1:], stdout)
	case "relay":
		return relayCommand(ctx, args[1:], os.Stdin, stdout)
	case "release":
		return releaseCommand(ctx, args[1:], stdout)
	case "recover-library":
		return recoverLibrary(ctx, args[1:], os.Stdin, stdout)
	case "reset-admin-password":
		return resetAdminPassword(ctx, args[1:], stdout)
	case "restore":
		return restore(ctx, args[1:], stdout)
	case "scan":
		return scan(ctx, args[1:], stdout)
	case "serve":
		return serve(ctx, args[1:])
	case "token":
		return tokenCommand(ctx, args[1:], stdout)
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], helpText)
	}
}

const helpText = `Usage: beamfall [command]

Commands:
  serve                  run the Beamfall Core server (default)
  capabilities [--version]
                         print runtime capabilities, or build metadata with --version
  apply-config           apply a console config document (workers, plugins,
                         libraries) from stdin
  export-config          export a console config document, libraries included
  library list           list library ids and names through the running server
  backup                 request a server-side backup
  mcp                    run a Model Context Protocol stdio server for AI agents
  pairing-code           mint a one-time owner pairing code to sign in a browser
  plugin                 manage dynamic plugin registries and addons
  plugin-server          run a self-hosted signed plugin registry HTTP server
  relay                  connect this server to a self-hosted relay
  release                release helper commands
  recover-library        recover a quarantined catalog into a new offline copy
  reset-admin-password   set the local admin password while the server is stopped
  restore                restore a backup while the server is stopped
  scan                   queue a library scan
  token                  manage local API tokens
  version                print build metadata
`

const libraryHelp = `Usage: beamfall library <command>

Commands:
  list   list library ids and names through the running server (admin API token)
`

// libraryCommand is the CLI's Library discovery step (CORE-1397): `scan
// --library-id` needs an id, and `library list` reads it with the same admin
// API token. It only reads; Library changes stay in the browser Console.
func libraryCommand(ctx context.Context, args []string, stdout io.Writer) error {
	if helpArg(args) {
		_, err := fmt.Fprint(stdout, libraryHelp)
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("library subcommand is required\n\n%s", libraryHelp)
	}
	if args[0] != "list" { // #nosec G602 -- args length checked above
		return fmt.Errorf("unknown library subcommand %q", args[0]) // #nosec G602 -- args length checked above
	}
	var opts cliHTTPOptions
	fs := commandFlagSet("beamfall library list", stdout)
	addHTTPFlags(fs, &opts)
	if helped, err := parseCommandFlags(fs, args[1:]); err != nil || helped { // #nosec G602 -- args length checked above
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	var resp struct {
		Libraries []struct {
			ID    string   `json:"id"`
			Title string   `json:"title"`
			Roots []string `json:"roots"`
		} `json:"libraries"`
	}
	if err := cliGraphQL(ctx, opts, "query Libraries { libraries { id title roots } }", map[string]any{}, &resp); err != nil {
		return err
	}
	if stdout == nil {
		return nil
	}
	for _, library := range resp.Libraries {
		if _, err := fmt.Fprintf(stdout, "id=%s title=%q roots=%q\n", library.ID, library.Title, library.Roots); err != nil {
			return err
		}
	}
	return nil
}

func helpCommand(stdout io.Writer) error {
	_, err := fmt.Fprint(stdout, helpText)
	return err
}

func commandFlagSet(name string, stdout io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	if stdout == nil {
		stdout = io.Discard
	}
	fs.SetOutput(stdout)
	return fs
}

func parseCommandFlags(fs *flag.FlagSet, args []string) (bool, error) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, nil
		}
		return false, err
	}
	return false, nil
}

func helpArg(args []string) bool {
	return len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help")
}
