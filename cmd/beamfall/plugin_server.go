package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginserver"
)

type trustedRegistryKeyFlags map[string]ed25519.PublicKey

func (f *trustedRegistryKeyFlags) String() string {
	return "KID=BASE64_RAW_URL_ED25519_PUBLIC_KEY"
}

func (f *trustedRegistryKeyFlags) Set(value string) error {
	kid, encoded, ok := strings.Cut(value, "=")
	kid = strings.TrimSpace(kid)
	encoded = strings.TrimSpace(encoded)
	if !ok || kid == "" || encoded == "" {
		return errors.New("trusted-key must be KID=BASE64_RAW_URL_ED25519_PUBLIC_KEY")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return errors.New("trusted-key must decode to a 32-byte Ed25519 public key")
	}
	if *f == nil {
		*f = make(trustedRegistryKeyFlags)
	}
	(*f)[kid] = ed25519.PublicKey(append([]byte(nil), raw...))
	return nil
}

func pluginServerCommand(ctx context.Context, args []string, stdout io.Writer) error {
	return runPluginServer(ctx, args, os.Getenv, stdout, slog.Default(), nil)
}

func runPluginServer(
	ctx context.Context,
	args []string,
	getenv func(string) string,
	stdout io.Writer,
	logger *slog.Logger,
	listenReady func(net.Addr),
) error {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if logger == nil {
		logger = slog.Default()
	}

	fs := commandFlagSet("beamfall plugin-server", stdout)
	var (
		listenAddr      string
		catalogPath     string
		revocationsPath string
		artifactsDir    string
		catalogMaxAge   time.Duration
		revCacheMaxAge  time.Duration
		allowThirdParty bool
		trustedKeys     trustedRegistryKeyFlags
	)
	defaultListen := strings.TrimSpace(getenv("BEAMFALL_PLUGIN_SERVER_LISTEN"))
	if defaultListen == "" {
		defaultListen = ":8090"
	}
	envAllowThirdParty := strings.TrimSpace(getenv("BEAMFALL_PLUGIN_SERVER_ALLOW_THIRD_PARTY"))
	defaultAllowThirdParty := strings.EqualFold(envAllowThirdParty, "true") || envAllowThirdParty == "1"
	fs.StringVar(&listenAddr, "listen", defaultListen, "TCP address to listen on")
	fs.StringVar(&catalogPath, "catalog", strings.TrimSpace(getenv("BEAMFALL_PLUGIN_SERVER_CATALOG_PATH")), "path to signed catalog-index.v2.json")
	fs.StringVar(&revocationsPath, "revocations", strings.TrimSpace(getenv("BEAMFALL_PLUGIN_SERVER_REVOCATIONS_PATH")), "optional path to signed revocations.json")
	fs.StringVar(&artifactsDir, "artifacts-dir", strings.TrimSpace(getenv("BEAMFALL_PLUGIN_SERVER_ARTIFACTS_DIR")), "optional directory holding plugin artifacts and .sig.json sidecars")
	fs.DurationVar(&catalogMaxAge, "catalog-max-age", 5*time.Minute, "Cache-Control max-age for catalog responses")
	fs.DurationVar(&revCacheMaxAge, "revocations-max-age", 5*time.Minute, "Cache-Control max-age for revocation responses")
	fs.BoolVar(&allowThirdParty, "allow-third-party", defaultAllowThirdParty, "allow third-party community plugin IDs in served catalogs")
	fs.Var(&trustedKeys, "trusted-key", "trusted registry public key as KID=BASE64_RAW_URL_ED25519_PUBLIC_KEY (repeatable)")

	if envKeys := strings.TrimSpace(getenv("BEAMFALL_PLUGIN_SERVER_TRUSTED_KEYS")); envKeys != "" {
		for _, pair := range strings.Split(envKeys, ",") {
			if strings.TrimSpace(pair) == "" {
				continue
			}
			if err := trustedKeys.Set(pair); err != nil {
				return fmt.Errorf("BEAMFALL_PLUGIN_SERVER_TRUSTED_KEYS: %w", err)
			}
		}
	}
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	roots, err := plugin.DefaultTrustRoots()
	if err != nil {
		return err
	}
	for id, key := range trustedKeys {
		if roots.MLDSA65["registry:"+id] != nil && !key.Equal(roots.Registries[id].PublicKey) {
			return fmt.Errorf("trusted key %q conflicts with paired registry root", id)
		}
		// CLI-only IDs are absent from the document verifier's root map.
		// Refuse an unpaired alias before it can bypass the paired policy.
		if roots.MLDSA65["registry:"+id] == nil {
			for pairedID, root := range roots.Registries {
				if roots.MLDSA65["registry:"+pairedID] != nil && key.Equal(root.PublicKey) {
					return fmt.Errorf("trusted key %q is an unpaired alias of registry %q", id, pairedID)
				}
			}
		}
	}
	srv, err := pluginserver.NewServer(pluginserver.ServerConfig{
		RegistryDocument:       roots.RegistryDocument,
		CatalogPath:            catalogPath,
		RevocationsPath:        revocationsPath,
		ArtifactsDir:           artifactsDir,
		TrustedKeys:            trustedKeys,
		AllowThirdParty:        allowThirdParty,
		CatalogCacheMaxAge:     catalogMaxAge,
		RevocationsCacheMaxAge: revCacheMaxAge,
	})
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("plugin-server listen %s: %w", listenAddr, err)
	}
	defer func() { _ = ln.Close() }()

	if listenReady != nil {
		listenReady(ln.Addr())
	}
	logger.Info("plugin server listening", "addr", ln.Addr().String())

	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 14,
	}

	sighup := make(chan os.Signal, 1)
	signal.Notify(sighup, syscall.SIGHUP)
	defer signal.Stop(sighup)

	serveErr := make(chan error, 1)
	go func() {
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

	for {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = httpServer.Shutdown(shutdownCtx)
			return <-serveErr
		case <-sighup:
			if err := srv.Reload(); err != nil {
				logger.Error("plugin server reload failed", "error", err.Error())
			} else {
				logger.Info("plugin server reloaded")
			}
		case err := <-serveErr:
			return err
		}
	}
}
