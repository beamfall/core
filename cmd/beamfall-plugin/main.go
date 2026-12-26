// Command beamfall-plugin is the developer CLI for authoring, validating,
// signing, testing, and publishing Beamfall addon packages (.bfp) and
// self-hosted Schema-2 plugin repositories.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/plugin/wasmrt"
	"github.com/beamfall/core/internal/pluginserver"
	"github.com/beamfall/core/internal/pluginsurface"
	"github.com/beamfall/core/internal/skins"
	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/catalogindex"
)

func main() {
	if err := runCLI(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func runCLI(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("subcommand required")
	}
	switch args[0] {
	case "init":
		return cmdInit(args[1:], stdout)
	case "validate":
		return cmdValidate(args[1:], stdout)
	case "keygen":
		return cmdKeygen(args[1:], stdout)
	case "pack":
		return cmdPack(args[1:], stdout)
	case "verify":
		return cmdVerify(args[1:], stdout)
	case "run":
		return cmdRun(args[1:], stdout, stderr)
	case "repo":
		if len(args) < 2 || args[1] != "build" {
			return errors.New("usage: beamfall-plugin repo build (--evidence-dir <dir> | --test-only | --empty) --dir <plugins-dir> --out <repo-dir> --base-url <url> --sign-key <reg.key> --key-id <reg-kid>")
		}
		return cmdRepoBuild(args[2:], stdout)
	case "-h", "--help", "help":
		printUsage(stdout)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `beamfall-plugin — Beamfall Addon Developer CLI

Usage:
  beamfall-plugin init <dir> --id <slug> [--template declarative|wasm-go|wasm-rust|wasm-ts|worker-provider]
  beamfall-plugin validate <path>
  beamfall-plugin keygen --out <prefix> [--kid <key-id>]
  beamfall-plugin pack --bundle <bundle.json> [--wasm <plugin.wasm>] [--manifest <manifest.json>] --out <out.bfp> [--sign-key <priv>] [--key-id <kid>] [--envelope-out <out.sig.json>]
  beamfall-plugin verify <file.bfp> [--envelope <file.sig.json>] [--pub-key <base64-or-file>] [--key-id <kid>]
  beamfall-plugin run <file.bfp> --op <op> --input <json|@file> [--config k=v] [--secret k=v] [--allow-origin origin] [--state-file path]
  beamfall-plugin repo build (--evidence-dir <dir> | --test-only | --empty) --dir <plugins-dir> --out <repo-dir> --base-url <url> --sign-key <reg.key> --key-id <reg-kid> [--author-key <auth.key> --author-kid <auth-kid>] [--allow-third-party]`)
}

// --- validate ---

func cmdValidate(args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: beamfall-plugin validate <path>")
	}
	target := strings.TrimSpace(args[0])
	raw, err := os.ReadFile(target) // #nosec G304,G703 -- CLI target path
	if err != nil {
		return err
	}
	if plugin.IsBFP(raw) {
		pkg, err := plugin.ParseBFP(raw)
		if err != nil {
			return err
		}
		if err := plugin.Validate(pkg.Bundle); err != nil {
			return err
		}
		if err := plugin.ValidateSurfaceSpecs(pkg.Bundle.ID, pkg.Bundle); err != nil {
			return err
		}
		appStoreEligible := pkg.Bundle.StoreSensitivity == "" && pkg.Manifest.Runtime == plugin.BFPRuntimeDeclarative
		return writeJSON(stdout, map[string]any{
			"valid":              true,
			"kind":               "bfp",
			"plugin_id":          string(pkg.Bundle.ID),
			"version":            pkg.Bundle.Version,
			"runtime":            pkg.Manifest.Runtime,
			"capabilities":       pkg.Manifest.Capabilities,
			"viewer_surfaces":    len(pkg.Manifest.ViewerSurfaces),
			"outbound_origins":   pkg.Manifest.Outbound,
			"extension_points":   len(pkg.Manifest.ExtensionPoints),
			"extends":            len(pkg.Manifest.Extends),
			"schedules":          len(pkg.Manifest.Schedules),
			"event_subscribes":   pkg.Manifest.EventSubscriptions,
			"skins":              len(pkg.Manifest.Skins),
			"store_sensitivity":  pkg.Bundle.StoreSensitivity,
			"app_store_eligible": appStoreEligible,
		})
	}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return fmt.Errorf("parse JSON %s: %w", target, err)
	}
	if _, hasTier := probe["tier"]; hasTier {
		pm, err := plugin.ParsePackageManifest(raw)
		if err != nil {
			return err
		}
		return writeJSON(stdout, map[string]any{
			"valid":            true,
			"kind":             "package-manifest",
			"plugin_id":        pm.ID,
			"version":          pm.Version,
			"tier":             pm.Tier,
			"viewer_surfaces":  len(pm.ViewerSurfaces),
			"extension_points": len(pm.ExtensionPoints),
			"extends":          len(pm.Extends),
		})
	}
	if _, hasFormat := probe["formatVersion"]; hasFormat {
		var m plugin.BFPManifest
		if err := decodeStrictJSON(raw, &m); err != nil {
			return fmt.Errorf("parse BFP manifest: %w", err)
		}
		if err := validateStandaloneBFPManifest(m); err != nil {
			return err
		}
		return writeJSON(stdout, map[string]any{
			"valid":            true,
			"kind":             "bfp-manifest",
			"plugin_id":        m.PluginID,
			"version":          m.Version,
			"runtime":          m.Runtime,
			"capabilities":     m.Capabilities,
			"viewer_surfaces":  len(m.ViewerSurfaces),
			"outbound_origins": m.Outbound,
			"schedules":        len(m.Schedules),
			"event_subscribes": m.EventSubscriptions,
			"skins":            len(m.Skins),
		})
	}

	var bundle plugin.Bundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return fmt.Errorf("parse bundle.json: %w", err)
	}
	if err := plugin.Validate(bundle); err != nil {
		return err
	}
	if err := plugin.ValidateSurfaceSpecs(bundle.ID, bundle); err != nil {
		return err
	}
	return writeJSON(stdout, map[string]any{
		"valid":              true,
		"kind":               "bundle",
		"plugin_id":          string(bundle.ID),
		"version":            bundle.Version,
		"sdk_floor":          bundle.SDKFloor,
		"sdk_ceiling":        bundle.SDKCeiling,
		"store_sensitivity":  bundle.StoreSensitivity,
		"app_store_eligible": bundle.StoreSensitivity == "",
	})
}

func validateStandaloneBFPManifest(m plugin.BFPManifest) error {
	// Validate via a minimal synthetic bundle + BuildBFPWithOptions so all
	// core BFP rules (capabilities, ViewerSurfaces, outbound origins,
	// extensions, schedules, events, and skins WCAG AA contrast) run identically.
	id := strings.TrimSpace(m.PluginID)
	if id == "" {
		return errors.New("manifest pluginID is required")
	}
	version := strings.TrimSpace(m.Version)
	if version == "" {
		version = "0.1.0"
	}
	floor := strings.TrimSpace(m.SDKFloor)
	if floor == "" {
		floor = sdk.Version
	}
	ceil := strings.TrimSpace(m.SDKCeiling)
	if ceil == "" {
		ceil = floor
	}
	synth := plugin.Bundle{
		ID:          plugin.ID(id),
		Version:     version,
		SDKFloor:    floor,
		SDKCeiling:  ceil,
		DisplayName: plugin.L(id),
		MediaLabel:  plugin.L("Item"),
		Layouts: []plugin.LayoutSpec{{
			ID:   "home",
			Role: "browse",
			Sections: []plugin.SectionSpec{{
				ID:     "all",
				Kind:   "grid",
				Title:  plugin.L("All"),
				Source: plugin.SourceSpec{Kind: "all-items"},
			}},
		}},
	}
	var fakeWasm []byte
	if m.Runtime == plugin.BFPRuntimeWasmWASIV1 || len(m.Capabilities) > 0 {
		fakeWasm = []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	}
	opts := plugin.BFPBuildOptions{
		ScorerThreshold:    m.ScorerThreshold,
		ViewerSurfaces:     m.ViewerSurfaces,
		Outbound:           m.Outbound,
		ExtensionPoints:    m.ExtensionPoints,
		Extends:            m.Extends,
		Permissions:        m.Permissions,
		Schedules:          m.Schedules,
		EventSubscriptions: m.EventSubscriptions,
		Skins:              m.Skins,
	}
	if _, err := plugin.BuildBFPWithOptions(synth, fakeWasm, m.Capabilities, opts); err != nil {
		return err
	}
	// Explicitly verify skin contrast ratio via internal/skins as defense-in-depth.
	for _, skin := range m.Skins {
		if ratio, err := skins.ContrastRatio(skin.Tokens["text"], skin.Tokens["bgRoot"]); err != nil || ratio < 4.5 {
			return fmt.Errorf("skin %q fails WCAG AA contrast on bgRoot", skin.ID)
		}
	}
	return nil
}

// --- keygen ---

func cmdKeygen(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var outPrefix, kid string
	fs.StringVar(&outPrefix, "out", "", "output file prefix (writes <prefix>.key, <prefix>.pub, <prefix>.kid)")
	fs.StringVar(&kid, "kid", "", "optional key ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	outPrefix = strings.TrimSpace(outPrefix)
	if outPrefix == "" {
		return errors.New("keygen requires --out <prefix>")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	kid = strings.TrimSpace(kid)
	if kid == "" {
		sum := sha256.Sum256(pub)
		kid = "bfk-" + hex.EncodeToString(sum[:6])
	}
	if err := os.MkdirAll(filepath.Dir(outPrefix), 0o750); err != nil {
		return err
	}
	privEncoded := base64.RawURLEncoding.EncodeToString(priv)
	pubEncoded := base64.RawURLEncoding.EncodeToString(pub)

	privPath := outPrefix + ".key"
	pubPath := outPrefix + ".pub"
	kidPath := outPrefix + ".kid"
	if err := os.WriteFile(privPath, []byte(privEncoded+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(pubPath, []byte(pubEncoded+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(kidPath, []byte(kid+"\n"), 0o600); err != nil {
		return err
	}
	return writeJSON(stdout, map[string]any{
		"kid":              kid,
		"algorithm":        "Ed25519",
		"public_key":       pubEncoded,
		"private_key_file": privPath,
		"public_key_file":  pubPath,
		"kid_file":         kidPath,
	})
}

// --- pack ---

func cmdPack(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("pack", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var bundlePath, wasmPath, manifestPath, outPath string
	var signKeyPath, keyID, authorKeyPath, authorKID, checksVersion, envelopeOut string
	fs.StringVar(&bundlePath, "bundle", "", "path to bundle.json")
	fs.StringVar(&wasmPath, "wasm", "", "optional path to plugin.wasm")
	fs.StringVar(&manifestPath, "manifest", "", "optional path to manifest.json")
	fs.StringVar(&outPath, "out", "", "output .bfp file path")
	fs.StringVar(&signKeyPath, "sign-key", "", "optional registry Ed25519 private key file or base64")
	fs.StringVar(&keyID, "key-id", "", "signing registry key ID")
	fs.StringVar(&authorKeyPath, "author-key", "", "optional separate author Ed25519 private key file or base64")
	fs.StringVar(&authorKID, "author-kid", "", "optional separate author key ID")
	fs.StringVar(&checksVersion, "checks-version", "1", "countersignature checks_version")
	fs.StringVar(&envelopeOut, "envelope-out", "", "optional .sig.json output path (defaults to <out>.sig.json when --sign-key is set)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(bundlePath) == "" || strings.TrimSpace(outPath) == "" {
		return errors.New("pack requires --bundle <bundle.json> and --out <out.bfp>")
	}

	bundleRaw, err := os.ReadFile(bundlePath) // #nosec G304 -- CLI --bundle path
	if err != nil {
		return err
	}
	var bundle plugin.Bundle
	if err := json.Unmarshal(bundleRaw, &bundle); err != nil {
		return fmt.Errorf("parse bundle.json: %w", err)
	}
	if err := plugin.Validate(bundle); err != nil {
		return err
	}
	if err := plugin.ValidateSurfaceSpecs(bundle.ID, bundle); err != nil {
		return err
	}

	var wasmBytes []byte
	if strings.TrimSpace(wasmPath) != "" {
		wasmBytes, err = os.ReadFile(wasmPath) // #nosec G304 -- CLI --wasm path
		if err != nil {
			return err
		}
	}

	var caps []string
	var opts plugin.BFPBuildOptions
	if strings.TrimSpace(manifestPath) != "" {
		mRaw, err := os.ReadFile(manifestPath) // #nosec G304,G703 -- CLI --manifest path
		if err != nil {
			return err
		}
		var m plugin.BFPManifest
		if err := decodeStrictJSON(mRaw, &m); err != nil {
			return fmt.Errorf("parse manifest.json: %w", err)
		}
		if v := strings.TrimSpace(m.Version); v != "" && v != bundle.Version {
			return fmt.Errorf("manifest.json version %q differs from bundle.json version %q; the pack takes its version from bundle.json, so make them match", v, bundle.Version)
		}
		caps = m.Capabilities
		opts = plugin.BFPBuildOptions{
			ScorerThreshold:    m.ScorerThreshold,
			ViewerSurfaces:     m.ViewerSurfaces,
			Outbound:           m.Outbound,
			ExtensionPoints:    m.ExtensionPoints,
			Extends:            m.Extends,
			Permissions:        m.Permissions,
			Schedules:          m.Schedules,
			EventSubscriptions: m.EventSubscriptions,
			Skins:              m.Skins,
		}
	}

	bfpBytes, err := plugin.BuildBFPWithOptions(bundle, wasmBytes, caps, opts)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(outPath, bfpBytes, 0o600); err != nil { // #nosec G703 -- CLI --out path
		return err
	}
	sum := sha256.Sum256(bfpBytes)
	digestHex := hex.EncodeToString(sum[:])

	var envFile string
	if strings.TrimSpace(signKeyPath) != "" {
		regPriv, err := loadPrivateKey(signKeyPath)
		if err != nil {
			return fmt.Errorf("load --sign-key: %w", err)
		}
		regKID := strings.TrimSpace(keyID)
		if regKID == "" {
			regKID = defaultKIDForKey(regPriv.Public().(ed25519.PublicKey))
		}
		authPriv := regPriv
		authKID := regKID
		if strings.TrimSpace(authorKeyPath) != "" {
			authPriv, err = loadPrivateKey(authorKeyPath)
			if err != nil {
				return fmt.Errorf("load --author-key: %w", err)
			}
			authKID = strings.TrimSpace(authorKID)
			if authKID == "" {
				authKID = defaultKIDForKey(authPriv.Public().(ed25519.PublicKey))
			}
		}
		envBytes, err := signArtifactEnvelope(string(bundle.ID), bundle.Version, digestHex, authKID, authPriv, regKID, regPriv, checksVersion, time.Now().UTC())
		if err != nil {
			return err
		}
		envFile = strings.TrimSpace(envelopeOut)
		if envFile == "" {
			envFile = outPath + ".sig.json"
		}
		if err := os.MkdirAll(filepath.Dir(envFile), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(envFile, append(envBytes, '\n'), 0o600); err != nil { // #nosec G703 -- CLI --envelope-out path
			return err
		}
	}

	return writeJSON(stdout, map[string]any{
		"out":        outPath,
		"plugin_id":  string(bundle.ID),
		"version":    bundle.Version,
		"sha256":     digestHex,
		"size_bytes": len(bfpBytes),
		"envelope":   envFile,
	})
}

// --- verify ---

func cmdVerify(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var envelopePath, pubKeyArg, keyID, authorPubArg, authorKID, checksVersion string
	fs.StringVar(&envelopePath, "envelope", "", "optional .sig.json envelope file")
	fs.StringVar(&pubKeyArg, "pub-key", "", "registry Ed25519 public key (base64url/base64 or file path)")
	fs.StringVar(&keyID, "key-id", "", "registry key ID")
	fs.StringVar(&authorPubArg, "author-pub-key", "", "optional separate author Ed25519 public key")
	fs.StringVar(&authorKID, "author-kid", "", "optional separate author key ID")
	fs.StringVar(&checksVersion, "checks-version", "1", "expected checks_version for trusted assessment")

	bfpPath, rest, err := splitLeadingPositional(args)
	if err != nil {
		return errors.New("usage: beamfall-plugin verify <file.bfp> [--envelope <file.sig.json>] [--pub-key <base64-or-file>] [--key-id <kid>]")
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if bfpPath == "" && fs.NArg() > 0 {
		bfpPath = fs.Arg(0)
	}
	if strings.TrimSpace(bfpPath) == "" {
		return errors.New("verify requires <file.bfp>")
	}

	raw, err := os.ReadFile(bfpPath) // #nosec G304,G703 -- CLI target path
	if err != nil {
		return err
	}
	pkg, err := plugin.ParseBFP(raw)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	digestHex := hex.EncodeToString(sum[:])

	trustState := string(plugin.PluginUnsigned)
	if strings.TrimSpace(envelopePath) != "" {
		envRaw, err := os.ReadFile(envelopePath) // #nosec G304,G703 -- CLI --envelope path
		if err != nil {
			return err
		}
		cv := strings.TrimSpace(checksVersion)
		boundChecks := map[string]struct{}{}
		if cv != "" {
			boundChecks[cv] = struct{}{}
		}
		roots := plugin.PluginTrustRoots{
			Registries:     map[string]plugin.RegistryTrustRoot{},
			Authors:        map[string]ed25519.PublicKey{},
			ChecksVersions: boundChecks,
		}
		if strings.TrimSpace(pubKeyArg) != "" {
			pub, err := loadPublicKey(pubKeyArg)
			if err != nil {
				return fmt.Errorf("load --pub-key: %w", err)
			}
			kid := strings.TrimSpace(keyID)
			if kid == "" {
				kid = defaultKIDForKey(pub)
			}
			roots.Registries[kid] = plugin.RegistryTrustRoot{
				PublicKey:      pub,
				ChecksVersions: boundChecks,
			}
			if strings.TrimSpace(authorPubArg) == "" {
				aKID := strings.TrimSpace(authorKID)
				if aKID == "" {
					aKID = kid
				}
				roots.Authors[aKID] = pub
			}
		}
		if strings.TrimSpace(authorPubArg) != "" {
			pub, err := loadPublicKey(authorPubArg)
			if err != nil {
				return fmt.Errorf("load --author-pub-key: %w", err)
			}
			aKID := strings.TrimSpace(authorKID)
			if aKID == "" {
				aKID = defaultKIDForKey(pub)
			}
			roots.Authors[aKID] = pub
		}
		assessment := plugin.AssessPluginTrust(raw, envRaw, roots, nil)
		trustState = string(assessment.State)
		if assessment.State == plugin.PluginTampered || assessment.State == plugin.PluginRevoked {
			return fmt.Errorf("artifact verification failed: trust state %s", assessment.State)
		}
		if strings.TrimSpace(pubKeyArg) != "" && assessment.State != plugin.PluginTrusted {
			return fmt.Errorf("artifact signature did not reach trusted state (got %s)", assessment.State)
		}
	}

	return writeJSON(stdout, map[string]any{
		"valid":        true,
		"plugin_id":    string(pkg.Bundle.ID),
		"version":      pkg.Bundle.Version,
		"runtime":      pkg.Manifest.Runtime,
		"sha256":       digestHex,
		"trust_state":  trustState,
		"capabilities": pkg.Manifest.Capabilities,
		"skins":        len(pkg.Manifest.Skins),
	})
}

// --- run ---

type repeatableFlag []string

func (r *repeatableFlag) String() string { return strings.Join(*r, ",") }
func (r *repeatableFlag) Set(v string) error {
	*r = append(*r, v)
	return nil
}

func cmdRun(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var op, inputArg, stateFile, profileID, libraryID string
	var configs, secretsFlags, allowOrigins repeatableFlag
	fs.StringVar(&op, "op", "", "WASM operation name")
	fs.StringVar(&inputArg, "input", "{}", "JSON input literal or @path/to/file.json")
	fs.Var(&configs, "config", "repeatable key=value config override")
	fs.Var(&secretsFlags, "secret", "repeatable ref=value secret binding")
	fs.Var(&allowOrigins, "allow-origin", "repeatable allowed outbound HTTP origin (default: deny all)")
	fs.StringVar(&stateFile, "state-file", "", "optional JSON file backing plugin KV state across runs")
	fs.StringVar(&profileID, "profile-id", "cli-profile", "caller profile ID for context")
	fs.StringVar(&libraryID, "library-id", "", "optional library ID for config context")

	bfpPath, rest, err := splitLeadingPositional(args)
	if err != nil {
		return errors.New("usage: beamfall-plugin run <file.bfp> --op <op> --input <json|@file> [--config k=v] [--secret k=v] [--allow-origin origin] [--state-file path]")
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if bfpPath == "" && fs.NArg() > 0 {
		bfpPath = fs.Arg(0)
	}
	op = strings.TrimSpace(op)
	if bfpPath == "" || op == "" {
		return errors.New("run requires <file.bfp> and --op <op>")
	}

	rawBFP, err := os.ReadFile(bfpPath) // #nosec G304,G703 -- CLI target path
	if err != nil {
		return err
	}
	pkg, err := plugin.ParseBFP(rawBFP)
	if err != nil {
		return err
	}
	if len(pkg.WasmBytes) == 0 {
		return errors.New("package is declarative and contains no WASM module")
	}

	inputBytes, err := readInputArg(inputArg)
	if err != nil {
		return err
	}
	cfgMap, err := parseKeyValueFlags(configs)
	if err != nil {
		return fmt.Errorf("--config: %w", err)
	}
	secMap, err := parseKeyValueFlags(secretsFlags)
	if err != nil {
		return fmt.Errorf("--secret: %w", err)
	}

	stateStore, err := openCLIStateStore(stateFile)
	if err != nil {
		return err
	}
	outbound := newCLIOutboundProxy(allowOrigins)

	ctx := context.Background()
	ctx = wasmrt.WithProfileID(ctx, profileID)
	if libraryID != "" {
		ctx = wasmrt.WithLibraryID(ctx, libraryID)
	}

	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	host, err := wasmrt.NewHost(ctx, wasmrt.HostOptions{
		Logger: logger,
		ConfigLookup: func(_ context.Context, _ sdk.ID, _ string) (map[string]string, error) {
			out := make(map[string]string, len(cfgMap))
			for k, v := range cfgMap {
				out[k] = v
			}
			return out, nil
		},
		Secrets:      cliSecretStore{vals: secMap},
		State:        stateStore,
		OutboundHTTP: outbound,
	})
	if err != nil {
		return err
	}
	defer func() { _ = host.Close(context.Background()) }()

	if err := host.LoadModule(ctx, pkg.Bundle.ID, pkg.Manifest, pkg.WasmBytes); err != nil {
		return err
	}

	var rawInput json.RawMessage = inputBytes
	var result json.RawMessage
	if err := host.Invoke(ctx, pkg.Bundle.ID, op, libraryID, rawInput, &result); err != nil {
		return err
	}
	diag, _ := host.Diagnostics(pkg.Bundle.ID)
	return writeJSON(stdout, map[string]any{
		"result":      result,
		"diagnostics": diag,
	})
}

type cliSecretStore struct {
	vals map[string]string
}

func (s cliSecretStore) ResolveSecret(_ context.Context, _ sdk.ID, ref string) (string, error) {
	if val, ok := s.vals[ref]; ok {
		return val, nil
	}
	return "", fmt.Errorf("secret %q not provided via --secret", ref)
}

type cliOutboundProxy struct {
	allowed map[string]bool
	client  *http.Client
}

func newCLIOutboundProxy(origins []string) *cliOutboundProxy {
	allowed := make(map[string]bool, len(origins))
	for _, raw := range origins {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if norm, err := plugin.NormalizeOutboundOrigin(raw); err == nil {
			allowed[norm] = true
		}
		if localNorm, err := plugin.NormalizeLocalOutboundOrigin(raw); err == nil {
			allowed[localNorm] = true
		}
	}
	return &cliOutboundProxy{
		allowed: allowed,
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (p *cliOutboundProxy) CheckOutbound(_ context.Context, _ string, rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return errors.New("invalid outbound URL")
	}
	origin := parsed.Scheme + "://" + parsed.Host
	if norm, err := plugin.NormalizeOutboundOrigin(origin); err == nil && p.allowed[norm] {
		return nil
	}
	if localNorm, err := plugin.NormalizeLocalOutboundOrigin(origin); err == nil && p.allowed[localNorm] {
		return nil
	}
	return fmt.Errorf("outbound origin %q not allowed (pass --allow-origin)", origin)
}

func (p *cliOutboundProxy) RequestOutbound(ctx context.Context, pluginID string, call wasmrt.WASMOutboundRequest) (wasmrt.WASMOutboundResponse, error) {
	if err := p.CheckOutbound(ctx, pluginID, call.URL); err != nil {
		return wasmrt.WASMOutboundResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, call.Method, call.URL, bytes.NewReader(call.Body))
	if err != nil {
		return wasmrt.WASMOutboundResponse{}, err
	}
	for k, vals := range call.Headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return wasmrt.WASMOutboundResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return wasmrt.WASMOutboundResponse{}, err
	}
	return wasmrt.WASMOutboundResponse{
		StatusCode: resp.StatusCode,
		Headers:    resp.Header.Clone(),
		Body:       body,
	}, nil
}

type cliStateStore struct {
	mu      sync.Mutex
	path    string
	records map[string]map[string]pluginsurface.StateEntry
}

func openCLIStateStore(path string) (*cliStateStore, error) {
	s := &cliStateStore{
		path:    strings.TrimSpace(path),
		records: map[string]map[string]pluginsurface.StateEntry{},
	}
	if s.path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(s.path) // #nosec G304,G703 -- CLI state file path
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s.records); err != nil {
		return nil, fmt.Errorf("parse state file %s: %w", s.path, err)
	}
	return s, nil
}

func (s *cliStateStore) flushLocked() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(s.records, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o750); err != nil {
		return err
	}
	return os.WriteFile(s.path, append(raw, '\n'), 0o600)
}

func (s *cliStateStore) GetPluginState(_ context.Context, pluginID, key string) (pluginsurface.StateEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, ok := s.records[pluginID]; ok {
		entry, exists := m[key]
		return entry, exists, nil
	}
	return pluginsurface.StateEntry{}, false, nil
}

func (s *cliStateStore) PutPluginState(_ context.Context, pluginID, key string, value json.RawMessage) (pluginsurface.StateEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.records[pluginID] == nil {
		s.records[pluginID] = map[string]pluginsurface.StateEntry{}
	}
	entry := pluginsurface.StateEntry{
		Key:       key,
		Value:     append(json.RawMessage(nil), value...),
		UpdatedAt: time.Now().UTC(),
	}
	s.records[pluginID][key] = entry
	if err := s.flushLocked(); err != nil {
		return pluginsurface.StateEntry{}, err
	}
	return entry, nil
}

func (s *cliStateStore) DeletePluginState(_ context.Context, pluginID, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, ok := s.records[pluginID]; ok {
		delete(m, key)
	}
	return s.flushLocked()
}

func (s *cliStateStore) ListPluginState(_ context.Context, pluginID, prefix string, limit int) ([]pluginsurface.StateEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.records[pluginID]
	keys := make([]string, 0, len(m))
	for k := range m {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	out := make([]pluginsurface.StateEntry, 0, len(keys))
	for _, k := range keys {
		out = append(out, m[k])
	}
	return out, nil
}

// --- repo build ---

func cmdRepoBuild(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("repo build", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var pluginsDir, outDir, baseURL, evidenceDir string
	var testOnly, empty bool
	fs.StringVar(&evidenceDir, "evidence-dir", "", "per-artifact evidence directories containing provenance.json, source.tar and notices")
	fs.BoolVar(&testOnly, "test-only", false, "synthesize metadata for local fixtures only")
	fs.BoolVar(&empty, "empty", false, "bootstrap an empty signed registry")
	var signKeyPath, keyID, authorKeyPath, authorKID, reviewerKeyPath, reviewerKID string
	var checksVersion, licenseExpr string
	var sequence uint64
	var allowThirdParty bool
	fs.StringVar(&pluginsDir, "dir", "", "input directory containing .bfp and/or .json plugin artifacts")
	fs.StringVar(&outDir, "out", "", "output repository directory")
	fs.StringVar(&baseURL, "base-url", "", "public base URL where the repository will be hosted")
	fs.StringVar(&signKeyPath, "sign-key", "", "registry Ed25519 private key file or base64")
	fs.StringVar(&keyID, "key-id", "", "registry key ID")
	fs.StringVar(&authorKeyPath, "author-key", "", "optional author Ed25519 private key file or base64 (defaults to --sign-key)")
	fs.StringVar(&authorKID, "author-kid", "", "optional author key ID (defaults to --key-id)")
	fs.StringVar(&reviewerKeyPath, "reviewer-key", "", "optional rights reviewer Ed25519 private key (defaults to --sign-key)")
	fs.StringVar(&reviewerKID, "reviewer-kid", "reviewer-1", "rights reviewer key ID")
	fs.StringVar(&checksVersion, "checks-version", "1", "countersignature checks_version")
	fs.StringVar(&licenseExpr, "license", "AGPL-3.0-only", "default SPDX license expression")
	fs.Uint64Var(&sequence, "sequence", 1, "monotonic Schema-2 catalog sequence number")
	fs.BoolVar(&allowThirdParty, "allow-third-party", false, "permit non-first-party community plugin IDs in verification")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(pluginsDir) == "" || strings.TrimSpace(outDir) == "" || strings.TrimSpace(baseURL) == "" || strings.TrimSpace(signKeyPath) == "" {
		return errors.New("repo build requires --dir, --out, --base-url, and --sign-key")
	}

	if (evidenceDir != "") == (testOnly || empty) || (testOnly && empty) {
		return errors.New("select exactly one of --evidence-dir, --test-only or --empty")
	}
	regPriv, err := loadPrivateKey(signKeyPath)
	if err != nil {
		return fmt.Errorf("load --sign-key: %w", err)
	}
	regPub := regPriv.Public().(ed25519.PublicKey)
	regKID := strings.TrimSpace(keyID)
	if regKID == "" {
		regKID = defaultKIDForKey(regPub)
	}

	authPriv := regPriv
	authPub := regPub
	authKID := regKID
	if strings.TrimSpace(authorKeyPath) != "" {
		authPriv, err = loadPrivateKey(authorKeyPath)
		if err != nil {
			return fmt.Errorf("load --author-key: %w", err)
		}
		authPub = authPriv.Public().(ed25519.PublicKey)
		authKID = strings.TrimSpace(authorKID)
		if authKID == "" {
			authKID = defaultKIDForKey(authPub)
		}
	}

	revPriv := regPriv
	revPub := regPub
	if strings.TrimSpace(reviewerKeyPath) != "" {
		revPriv, err = loadPrivateKey(reviewerKeyPath)
		if err != nil {
			return fmt.Errorf("load --reviewer-key: %w", err)
		}
		revPub = revPriv.Public().(ed25519.PublicKey)
	}
	revKID := strings.TrimSpace(reviewerKID)
	if revKID == "" {
		revKID = "reviewer-1"
	}

	entriesDir, err := os.ReadDir(pluginsDir)
	if err != nil {
		return err
	}
	var artifactPaths []string
	for _, de := range entriesDir {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".sig.json") {
			continue
		}
		if strings.HasSuffix(lower, ".bfp") || strings.HasSuffix(lower, ".json") {
			artifactPaths = append(artifactPaths, filepath.Join(pluginsDir, name))
		}
	}
	sort.Strings(artifactPaths)
	if empty && len(artifactPaths) > 0 {
		return errors.New("--empty requires no artifacts")
	}
	if !empty && len(artifactPaths) == 0 {
		return fmt.Errorf("no .bfp or .json plugin artifacts found in %s", pluginsDir)
	}

	artifactsOutDir := filepath.Join(outDir, "artifacts")
	if err := os.MkdirAll(artifactsOutDir, 0o750); err != nil {
		return err
	}

	now := time.Now().UTC().Truncate(time.Second)
	policy, err := catalogindex.SignPolicy(catalogindex.Policy{
		PolicyID:              "REPO-POLICY-1",
		IssuedAt:              now,
		Licenses:              []catalogindex.PolicyLicense{{Expression: licenseExpr}},
		Reviewers:             []catalogindex.PolicyReviewer{{KeyID: revKID, Identity: "Repository Maintainer", PublicKey: base64.RawURLEncoding.EncodeToString(revPub)}},
		AttestationMaxAgeDays: 365,
	}, regKID, regPriv)
	if err != nil {
		return err
	}
	policyDigest, err := catalogindex.PolicyDigest(policy.Policy)
	if err != nil {
		return err
	}

	cleanBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	catalogEntries := make([]catalogindex.Entry, 0, len(artifactPaths))
	for _, path := range artifactPaths {
		raw, err := os.ReadFile(path) // #nosec G304,G703 -- CLI --in file path
		if err != nil {
			return err
		}
		var bundle plugin.Bundle
		ext := ".json"
		if plugin.IsBFP(raw) {
			pkg, err := plugin.ParseBFP(raw)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			bundle = pkg.Bundle
			ext = ".bfp"
		} else {
			if err := json.Unmarshal(raw, &bundle); err != nil {
				return fmt.Errorf("%s: parse bundle JSON: %w", path, err)
			}
			if err := plugin.Validate(bundle); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}

		sum := sha256.Sum256(raw)
		digestHex := hex.EncodeToString(sum[:])
		deliveryRef := fmt.Sprintf("%s-%s%s", bundle.ID, bundle.Version, ext)
		entry := catalogindex.Entry{
			PluginID:       string(bundle.ID),
			Version:        bundle.Version,
			SDKFloor:       bundle.SDKFloor,
			SDKCeiling:     bundle.SDKCeiling,
			ArtifactSHA256: digestHex,
			DeliveryRef:    deliveryRef,
			Legal: catalogindex.Legal{
				LicenseExpression: licenseExpr,
				RightsAttestation: catalogindex.RightsAttestation{
					ReviewerKeyID:    revKID,
					ReviewerIdentity: "Repository Maintainer",
					ReviewedAt:       now,
					Disposition:      catalogindex.DispositionApproved,
				},
			},
		}
		if testOnly {
			entry.Legal.Notices = []catalogindex.Notice{{Path: "LICENSE", SHA256: digestHex}}
			entry.Legal.SourceRepository = cleanBase + "/source/" + string(bundle.ID)
			entry.Legal.SourceCommit = digestHex[:40]
			entry.Legal.SourceSHA256 = digestHex
			entry.Legal.ProvenanceSHA256 = digestHex
		} else if err := applyEvidence(&entry, raw, filepath.Join(evidenceDir, filepath.Base(path))); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		entry.Legal.RightsAttestation, err = catalogindex.SignRightsAttestation(entry, policyDigest, revPriv)
		if err != nil {
			return err
		}
		if err := catalogindex.VerifyEntry(entry, policy, map[string]ed25519.PublicKey{regKID: regPub}, now); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(artifactsOutDir, deliveryRef), raw, 0o600); err != nil { // #nosec G703 -- sanitized deliveryRef under CLI output dir
			return err
		}
		envBytes, err := signArtifactEnvelope(string(bundle.ID), bundle.Version, digestHex, authKID, authPriv, regKID, regPriv, checksVersion, now)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(artifactsOutDir, deliveryRef+".sig.json"), append(envBytes, '\n'), 0o600); err != nil { // #nosec G703 -- sanitized deliveryRef under CLI output dir
			return err
		}

		catalogEntries = append(catalogEntries, entry)
	}

	signedCatalog, err := catalogindex.SignIndex(catalogindex.Index{
		SchemaVersion: catalogindex.SchemaVersionV2, // The repository endpoint promises schema 2.
		Sequence:      sequence,
		IssuedAt:      now,
		Entries:       catalogEntries,
	}, policy, regKID, regPriv)
	if err != nil {
		return err
	}
	catalogRaw, err := json.MarshalIndent(signedCatalog, "", "  ")
	if err != nil {
		return err
	}
	catalogPath := filepath.Join(outDir, "catalog-index.v2.json")
	if err := os.WriteFile(catalogPath, append(catalogRaw, '\n'), 0o600); err != nil {
		return err
	}

	revRaw, err := signRevocationDocument(regPriv, regKID, 1, []string{}, now)
	if err != nil {
		return err
	}
	revPath := filepath.Join(outDir, "revocations.json")
	if err := os.WriteFile(revPath, append(revRaw, '\n'), 0o600); err != nil {
		return err
	}

	keysDoc := struct {
		Keys []struct {
			KeyID     string `json:"key_id"`
			Algorithm string `json:"algorithm"`
			PublicKey string `json:"public_key"`
		} `json:"keys"`
	}{
		Keys: []struct {
			KeyID     string `json:"key_id"`
			Algorithm string `json:"algorithm"`
			PublicKey string `json:"public_key"`
		}{{
			KeyID:     regKID,
			Algorithm: "Ed25519",
			PublicKey: base64.RawURLEncoding.EncodeToString(regPub),
		}},
	}
	keysRaw, err := json.MarshalIndent(keysDoc, "", "  ")
	if err != nil {
		return err
	}
	keysPath := filepath.Join(outDir, "keys.json")
	if err := os.WriteFile(keysPath, append(keysRaw, '\n'), 0o600); err != nil {
		return err
	}

	// Self-verify the emitted repository using pluginserver.NewServer.
	srv, err := pluginserver.NewServer(pluginserver.ServerConfig{
		CatalogPath:     catalogPath,
		RevocationsPath: revPath,
		ArtifactsDir:    artifactsOutDir,
		TrustedKeys:     map[string]ed25519.PublicKey{regKID: regPub},
		AllowThirdParty: allowThirdParty,
	})
	if err != nil {
		return fmt.Errorf("self-verify repository with pluginserver: %w", err)
	}
	_ = srv.Close()

	return writeJSON(stdout, map[string]any{
		"out":               outDir,
		"base_url":          cleanBase,
		"catalog":           catalogPath,
		"keys":              keysPath,
		"revocations":       revPath,
		"registry_key_id":   regKID,
		"registry_pub_key":  base64.RawURLEncoding.EncodeToString(regPub),
		"author_key_id":     authKID,
		"author_pub_key":    base64.RawURLEncoding.EncodeToString(authPub),
		"checks_version":    checksVersion,
		"entries":           len(catalogEntries),
		"allow_third_party": allowThirdParty,
	})
}

// --- Signing & encoding helpers matching internal/plugin & internal/pluginserver ---

type cliArtifactManifest struct {
	PluginID       string    `json:"plugin_id"`
	Version        string    `json:"version"`
	ArtifactSHA256 string    `json:"artifact_sha256"`
	AuthorKeyID    string    `json:"author_key_id"`
	IssuedAt       time.Time `json:"issued_at"`
}

type cliAuthorSigned struct {
	Manifest        cliArtifactManifest `json:"manifest"`
	AuthorSignature string              `json:"author_signature"`
}

type cliCountersignedEnvelope struct {
	AuthorSigned             cliAuthorSigned `json:"author_signed"`
	ChecksVersion            string          `json:"checks_version"`
	RegistryKeyID            string          `json:"registry_key_id"`
	RegistryCountersignature string          `json:"registry_countersignature"`
}

func signArtifactEnvelope(
	pluginID, version, digestHex string,
	authorKeyID string, authorPriv ed25519.PrivateKey,
	regKeyID string, regPriv ed25519.PrivateKey,
	checksVersion string,
	issuedAt time.Time,
) ([]byte, error) {
	m := cliArtifactManifest{
		PluginID:       pluginID,
		Version:        version,
		ArtifactSHA256: digestHex,
		AuthorKeyID:    authorKeyID,
		IssuedAt:       issuedAt.UTC(),
	}
	canonM, err := json.Marshal(map[string]any{
		"artifact_sha256": m.ArtifactSHA256,
		"author_key_id":   m.AuthorKeyID,
		"issued_at":       m.IssuedAt,
		"plugin_id":       m.PluginID,
		"version":         m.Version,
	})
	if err != nil {
		return nil, err
	}
	authSig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(authorPriv, canonM))
	var genericM any
	if err := json.Unmarshal(canonM, &genericM); err != nil {
		return nil, err
	}
	canonReg, err := json.Marshal(map[string]any{
		"author_signature": authSig,
		"manifest":         genericM,
	})
	if err != nil {
		return nil, err
	}
	regSig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(regPriv, canonReg))
	env := cliCountersignedEnvelope{
		AuthorSigned: cliAuthorSigned{
			Manifest:        m,
			AuthorSignature: authSig,
		},
		ChecksVersion:            checksVersion,
		RegistryKeyID:            regKeyID,
		RegistryCountersignature: regSig,
	}
	return json.MarshalIndent(env, "", "  ")
}

func signRevocationDocument(regPriv ed25519.PrivateKey, regKeyID string, version int, revoked []string, issuedAt time.Time) ([]byte, error) {
	if revoked == nil {
		revoked = []string{}
	}
	list := pluginserver.RevocationList{
		Version:       version,
		IssuedAt:      issuedAt.UTC(),
		RevokedKeyIDs: revoked,
	}
	payloadRaw, err := json.Marshal(struct {
		List          pluginserver.RevocationList `json:"list"`
		RegistryKeyID string                      `json:"registry_key_id"`
	}{
		List:          list,
		RegistryKeyID: regKeyID,
	})
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(payloadRaw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(generic)
	if err != nil {
		return nil, err
	}
	doc := pluginserver.SignedRevocationList{
		List:          list,
		RegistryKeyID: regKeyID,
		Signature:     base64.RawURLEncoding.EncodeToString(ed25519.Sign(regPriv, canonical)),
	}
	return json.MarshalIndent(doc, "", "  ")
}

func loadPrivateKey(src string) (ed25519.PrivateKey, error) {
	rawText := strings.TrimSpace(src)
	if data, err := os.ReadFile(rawText); err == nil { // #nosec G304,G703 -- CLI key path or inline material
		rawText = strings.TrimSpace(string(data))
	}
	keyBytes, err := decodeKeyMaterial(rawText)
	if err != nil {
		return nil, err
	}
	switch len(keyBytes) {
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(keyBytes), nil
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(keyBytes), nil
	default:
		return nil, fmt.Errorf("invalid Ed25519 private key length %d", len(keyBytes))
	}
}

func loadPublicKey(src string) (ed25519.PublicKey, error) {
	rawText := strings.TrimSpace(src)
	if data, err := os.ReadFile(rawText); err == nil { // #nosec G304,G703 -- CLI key path or inline material
		rawText = strings.TrimSpace(string(data))
	}
	keyBytes, err := decodeKeyMaterial(rawText)
	if err != nil {
		return nil, err
	}
	if len(keyBytes) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid Ed25519 public key length %d", len(keyBytes))
	}
	return ed25519.PublicKey(keyBytes), nil
}

func decodeKeyMaterial(encoded string) ([]byte, error) {
	encoded = strings.TrimSpace(encoded)
	if raw, err := base64.RawURLEncoding.DecodeString(encoded); err == nil && len(raw) > 0 {
		return raw, nil
	}
	if raw, err := base64.StdEncoding.DecodeString(encoded); err == nil && len(raw) > 0 {
		return raw, nil
	}
	if raw, err := base64.RawStdEncoding.DecodeString(encoded); err == nil && len(raw) > 0 {
		return raw, nil
	}
	if raw, err := hex.DecodeString(encoded); err == nil && len(raw) > 0 {
		return raw, nil
	}
	return nil, errors.New("could not decode Ed25519 key material")
}

func defaultKIDForKey(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "bfk-" + hex.EncodeToString(sum[:6])
}

func readInputArg(arg string) ([]byte, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return []byte("{}"), nil
	}
	if strings.HasPrefix(arg, "@") {
		raw, err := os.ReadFile(strings.TrimPrefix(arg, "@")) // #nosec G304,G703 -- CLI @file input argument
		if err != nil {
			return nil, err
		}
		if !json.Valid(raw) {
			return nil, errors.New("input file does not contain valid JSON")
		}
		return raw, nil
	}
	if !json.Valid([]byte(arg)) {
		return nil, errors.New("--input is not valid JSON")
	}
	return []byte(arg), nil
}

func parseKeyValueFlags(items []string) (map[string]string, error) {
	out := make(map[string]string, len(items))
	for _, item := range items {
		k, v, ok := strings.Cut(item, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("expected key=value, got %q", item)
		}
		out[k] = v
	}
	return out, nil
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing tokens in JSON")
	}
	return nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
