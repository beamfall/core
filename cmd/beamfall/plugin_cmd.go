package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/plugin"
)

const pluginHelp = `Usage: beamfall plugin <command> [flags]

Commands:
  list            list built-in, active, and staged plugins
  registry        manage configured plugin registries and offline mode
  search          query available plugins from configured registries
  install         download, verify, and stage a plugin from a registry catalog
  sideload        validate and stage a local bundle or .bfp archive (--confirm required)
  remove          stage removal of a dynamically installed plugin
  rollback        stage rollback to the previous dynamic inventory snapshot
  pack            build a verifiable .bfp archive from a bundle JSON and optional WASI binary
  export-builtin  export a compiled first-party bundle as a .bfp archive or JSON
`

const pluginRegistryHelp = `Usage: beamfall plugin registry <list|add|remove|offline> [flags]
`

type registryKeyFlagMap map[string]string

func (f *registryKeyFlagMap) String() string {
	return "KID=BASE64_RAW_URL_ED25519_PUBLIC_KEY"
}

func (f *registryKeyFlagMap) Set(value string) error {
	kid, encoded, ok := strings.Cut(value, "=")
	kid = strings.TrimSpace(kid)
	encoded = strings.TrimSpace(encoded)
	if !ok || kid == "" || encoded == "" {
		return errors.New("public-key must be KID=BASE64_RAW_URL_ED25519_PUBLIC_KEY")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return errors.New("public-key must decode to a 32-byte Ed25519 public key")
	}
	if *f == nil {
		*f = make(registryKeyFlagMap)
	}
	(*f)[kid] = encoded
	return nil
}

func pluginCommand(ctx context.Context, args []string, stdout io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if len(args) == 0 || helpArg(args[:1]) { // #nosec G602 -- args length checked above
		_, err := fmt.Fprint(stdout, pluginHelp)
		return err
	}
	switch args[0] { // #nosec G602 -- args length checked above
	case "list":
		return pluginListCommand(args[1:], stdout) // #nosec G602 -- args length checked above
	case "registry":
		return pluginRegistryCommand(ctx, args[1:], stdout) // #nosec G602 -- args length checked above
	case "search":
		return pluginSearchCommand(ctx, args[1:], stdout) // #nosec G602 -- args length checked above
	case "install":
		return pluginInstallCommand(ctx, args[1:], stdout) // #nosec G602 -- args length checked above
	case "sideload":
		return pluginSideloadCommand(args[1:], stdout) // #nosec G602 -- args length checked above
	case "remove":
		return pluginRemoveCommand(args[1:], stdout) // #nosec G602 -- args length checked above
	case "rollback":
		return pluginRollbackCommand(args[1:], stdout) // #nosec G602 -- args length checked above
	case "pack":
		return pluginPackCommand(args[1:], stdout) // #nosec G602 -- args length checked above
	case "export-builtin":
		return pluginExportBuiltinCommand(args[1:], stdout) // #nosec G602 -- args length checked above
	default:
		return fmt.Errorf("unknown plugin subcommand %q\n\n%s", args[0], pluginHelp) // #nosec G602 -- args length checked above
	}
}

func defaultPluginDataDir() string {
	cfg := config.Default()
	if value := strings.TrimSpace(os.Getenv("BEAMFALL_DATA_DIR")); value != "" {
		cfg.DataDir = value
	}
	return filepath.Clean(cfg.DataDir)
}

func defaultPluginCoreOnly() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("BEAMFALL_CORE_ONLY")), "true") ||
		strings.TrimSpace(os.Getenv("BEAMFALL_CORE_ONLY")) == "1"
}

func openCLIAddonManager(dataDir string) (*plugin.AddonManager, error) {
	return openCLIAddonManagerWithCoreOnly(dataDir, defaultPluginCoreOnly())
}

func openCLIAddonManagerWithCoreOnly(dataDir string, coreOnly bool) (*plugin.AddonManager, error) {
	cleaned := strings.TrimSpace(dataDir)
	if cleaned == "" {
		return nil, errors.New("--data-dir is required")
	}
	cleaned = filepath.Clean(cleaned)
	invDir := filepath.Join(cleaned, "plugins", "inventory")
	var builtins []plugin.Bundle
	var hooks app.Hooks
	if !coreOnly {
		builtins = firstPartyBundles()
		hooks = firstPartyHooks()
	}
	inv, err := plugin.OpenInventory(invDir, builtins, app.ScrobbleCredentialRefOption(hooks.ScrobbleAdapters))
	if err != nil {
		return nil, err
	}
	roots, err := plugin.DefaultTrustRoots()
	if err != nil {
		return nil, err
	}
	return plugin.NewAddonManager(cleaned, inv, roots), nil
}

func pluginListCommand(args []string, stdout io.Writer) error {
	fs := commandFlagSet("beamfall plugin list", stdout)
	dataDir := defaultPluginDataDir()
	coreOnly := defaultPluginCoreOnly()
	asJSON := false
	fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
	fs.BoolVar(&coreOnly, "core-only", coreOnly, "ignore compiled first-party plugins")
	fs.BoolVar(&asJSON, "json", false, "output JSON")
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	mgr, err := openCLIAddonManagerWithCoreOnly(dataDir, coreOnly)
	if err != nil {
		return err
	}
	items, err := mgr.ListInstalled()
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	}
	for _, item := range items {
		kind := "dynamic"
		runtimeMode := plugin.BFPRuntimeDeclarative
		if item.Executable {
			kind = "executable"
			runtimeMode = "builtin"
		} else if item.HasWASM {
			runtimeMode = plugin.BFPRuntimeWasmWASIV1
		}
		_, err := fmt.Fprintf(stdout, "id=%s version=%s source=%s runtime=%s trust=%s provenance=%s staged=%v\n",
			item.PluginID, item.Version, kind, runtimeMode, item.TrustState, item.Provenance, item.Staged)
		if err != nil {
			return err
		}
	}
	return nil
}

func pluginRegistryCommand(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) == 0 || helpArg(args[:1]) { // #nosec G602 -- args length checked above
		_, err := fmt.Fprint(stdout, pluginRegistryHelp)
		return err
	}
	switch args[0] { // #nosec G602 -- args length checked above
	case "list":
		fs := commandFlagSet("beamfall plugin registry list", stdout)
		dataDir := defaultPluginDataDir()
		asJSON := false
		fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
		fs.BoolVar(&asJSON, "json", false, "output JSON")
		if helped, err := parseCommandFlags(fs, args[1:]); err != nil || helped { // #nosec G602 -- args length checked above
			return err
		}
		mgr, err := openCLIAddonManager(dataDir)
		if err != nil {
			return err
		}
		cfg, err := mgr.Config()
		if err != nil {
			return err
		}
		if asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(cfg)
		}
		if _, err := fmt.Fprintf(stdout, "offline_mode=%v registries=%d\n", cfg.OfflineMode, len(cfg.Registries)); err != nil {
			return err
		}
		for _, reg := range cfg.Registries {
			if _, err := fmt.Fprintf(stdout, "id=%s name=%q url=%s enabled=%v third_party=%v allow_unsigned=%v official=%v\n",
				reg.ID, reg.Name, reg.BaseURL, reg.Enabled, reg.AllowThirdParty, reg.AllowUnsigned, mgr.IsOfficialRegistry(reg)); err != nil {
				return err
			}
		}
		return nil

	case "add":
		fs := commandFlagSet("beamfall plugin registry add", stdout)
		dataDir := defaultPluginDataDir()
		var (
			id              string
			name            string
			baseURL         string
			catalogURL      string
			revocationsURL  string
			checksVersion   string
			allowThirdParty bool
			allowUnsigned   bool
			allowLocal      bool
			fetchKeys       bool
			disabled        bool
			keys            registryKeyFlagMap
			authorKeys      registryKeyFlagMap
		)
		fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
		fs.StringVar(&id, "id", "", "unique registry identifier")
		fs.StringVar(&name, "name", "", "display name")
		fs.StringVar(&baseURL, "url", "", "registry base URL")
		fs.StringVar(&catalogURL, "catalog-url", "", "optional explicit catalog-index.v2.json URL")
		fs.StringVar(&revocationsURL, "revocations-url", "", "optional explicit revocations.json URL")
		fs.StringVar(&checksVersion, "checks-version", "", "optional pinned checks version")
		fs.Var(&keys, "public-key", "trusted registry public key KID=BASE64_RAW_URL_ED25519_PUBLIC_KEY (repeatable)")
		fs.Var(&authorKeys, "author-key", "trusted community author public key KID=BASE64_RAW_URL_ED25519_PUBLIC_KEY (repeatable)")
		fs.BoolVar(&allowThirdParty, "allow-third-party", false, "admit third-party plugin IDs from this registry")
		fs.BoolVar(&allowUnsigned, "allow-unsigned", false, "admit unsigned bundles matching the verified catalog from this registry")
		fs.BoolVar(&allowLocal, "allow-local", false, "allow connecting to loopback or private-network addresses for this registry")
		fs.BoolVar(&fetchKeys, "fetch-keys", false, "fetch registry public keys from <url>/keys.json")
		fs.BoolVar(&disabled, "disabled", false, "add registry in disabled state")
		if helped, err := parseCommandFlags(fs, args[1:]); err != nil || helped { // #nosec G602 -- args length checked above
			return err
		}
		mgr, err := openCLIAddonManager(dataDir)
		if err != nil {
			return err
		}
		if fetchKeys {
			fetched, err := mgr.FetchRegistryKeysWithOptions(ctx, baseURL, allowLocal)
			if err != nil {
				return err
			}
			if keys == nil {
				keys = make(registryKeyFlagMap, len(fetched))
			}
			for kid, encoded := range fetched {
				if _, exists := keys[kid]; !exists {
					keys[kid] = encoded
				}
			}
		}
		cfg, err := mgr.Config()
		if err != nil {
			return err
		}
		if name == "" {
			name = id
		}
		entry := plugin.RegistrySource{
			ID:              id,
			Name:            name,
			BaseURL:         baseURL,
			CatalogURL:      catalogURL,
			RevocationsURL:  revocationsURL,
			PublicKeys:      keys,
			AuthorKeys:      authorKeys,
			ChecksVersion:   checksVersion,
			AllowThirdParty: allowThirdParty,
			AllowUnsigned:   allowUnsigned,
			AllowLocal:      allowLocal,
			Enabled:         !disabled,
		}
		replaced := false
		for i, existing := range cfg.Registries {
			if existing.ID == entry.ID {
				cfg.Registries[i] = entry
				replaced = true
				break
			}
		}
		if !replaced {
			cfg.Registries = append(cfg.Registries, entry)
		}
		saved, err := mgr.SaveConfig(cfg)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "saved registry %s (total=%d)\n", entry.ID, len(saved.Registries))
		return err

	case "remove":
		fs := commandFlagSet("beamfall plugin registry remove", stdout)
		dataDir := defaultPluginDataDir()
		var id string
		fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
		fs.StringVar(&id, "id", "", "registry identifier to remove")
		if helped, err := parseCommandFlags(fs, args[1:]); err != nil || helped { // #nosec G602 -- args length checked above
			return err
		}
		if id == "" && fs.NArg() == 1 {
			id = fs.Arg(0)
		}
		if strings.TrimSpace(id) == "" {
			return errors.New("registry id is required")
		}
		mgr, err := openCLIAddonManager(dataDir)
		if err != nil {
			return err
		}
		cfg, err := mgr.Config()
		if err != nil {
			return err
		}
		next := make([]plugin.RegistrySource, 0, len(cfg.Registries))
		found := false
		for _, reg := range cfg.Registries {
			if reg.ID == id {
				found = true
				continue
			}
			next = append(next, reg)
		}
		if !found {
			return fmt.Errorf("%w: %s", plugin.ErrRegistryNotFound, id)
		}
		cfg.Registries = next
		saved, err := mgr.SaveConfig(cfg)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "removed registry %s (total=%d)\n", id, len(saved.Registries))
		return err

	case "offline":
		fs := commandFlagSet("beamfall plugin registry offline", stdout)
		dataDir := defaultPluginDataDir()
		enable := true
		fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
		fs.BoolVar(&enable, "enabled", true, "enable or disable offline mode")
		if helped, err := parseCommandFlags(fs, args[1:]); err != nil || helped { // #nosec G602 -- args length checked above
			return err
		}
		if fs.NArg() == 1 {
			switch strings.ToLower(strings.TrimSpace(fs.Arg(0))) {
			case "true", "on", "1", "enable", "enabled":
				enable = true
			case "false", "off", "0", "disable", "disabled":
				enable = false
			default:
				return fmt.Errorf("invalid offline value %q (expected true/false or on/off)", fs.Arg(0))
			}
		} else if fs.NArg() > 1 {
			return fmt.Errorf("unexpected argument %q", fs.Arg(1))
		}
		mgr, err := openCLIAddonManager(dataDir)
		if err != nil {
			return err
		}
		cfg, err := mgr.Config()
		if err != nil {
			return err
		}
		cfg.OfflineMode = enable
		saved, err := mgr.SaveConfig(cfg)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "offline_mode=%v\n", saved.OfflineMode)
		return err

	default:
		return fmt.Errorf("unknown registry subcommand %q\n\n%s", args[0], pluginRegistryHelp) // #nosec G602 -- args length checked above
	}
}

func pluginSearchCommand(ctx context.Context, args []string, stdout io.Writer) error {
	fs := commandFlagSet("beamfall plugin search", stdout)
	dataDir := defaultPluginDataDir()
	var (
		registryID string
		query      string
		offline    bool
		asJSON     bool
	)
	fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
	fs.StringVar(&registryID, "registry", "", "filter to one registry ID")
	fs.StringVar(&query, "query", "", "filter entries by substring")
	fs.BoolVar(&offline, "offline", false, "read cached catalog only without network requests")
	fs.BoolVar(&asJSON, "json", false, "output JSON")
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	mgr, err := openCLIAddonManager(dataDir)
	if err != nil {
		return err
	}
	entries, _, err := mgr.Catalog(ctx, registryID, !offline)
	if err != nil && len(entries) == 0 {
		return err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var matched []plugin.CatalogPluginEntry
	for _, item := range entries {
		if q == "" || strings.Contains(strings.ToLower(item.Entry.PluginID), q) ||
			strings.Contains(strings.ToLower(item.Entry.Legal.LicenseExpression), q) {
			matched = append(matched, item)
		}
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(matched)
	}
	for _, item := range matched {
		_, err := fmt.Fprintf(stdout, "registry=%s official=%v id=%s version=%s license=%s installed=%v staged=%v\n",
			item.RegistryID, item.Official, item.Entry.PluginID, item.Entry.Version, item.Entry.Legal.LicenseExpression, item.Installed, item.Staged)
		if err != nil {
			return err
		}
	}
	return nil
}

func pluginInstallCommand(ctx context.Context, args []string, stdout io.Writer) error {
	fs := commandFlagSet("beamfall plugin install", stdout)
	dataDir := defaultPluginDataDir()
	var (
		registryID string
		version    string
		confirm    bool
	)
	fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
	fs.StringVar(&registryID, "registry", "", "preferred registry ID")
	fs.StringVar(&version, "version", "", "optional plugin version")
	fs.BoolVar(&confirm, "confirm", false, "confirm installing an unsigned plugin from a non-official server")
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("plugin ID argument is required")
	}
	pluginID := string(plugin.CanonicalID(plugin.ID(strings.TrimSpace(fs.Arg(0)))))
	mgr, err := openCLIAddonManager(dataDir)
	if err != nil {
		return err
	}
	entry, err := mgr.InstallFromCatalogWithOptions(ctx, plugin.CatalogInstallOptions{
		RegistryID: registryID,
		PluginID:   pluginID,
		Version:    version,
		Confirm:    confirm,
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "staged plugin=%s sha256=%s trust=%s provenance=%s (restart server to apply)\n",
		pluginID, entry.ArtifactSHA256, entry.Trust.State, entry.Provenance)
	return err
}

func pluginSideloadCommand(args []string, stdout io.Writer) error {
	fs := commandFlagSet("beamfall plugin sideload", stdout)
	dataDir := defaultPluginDataDir()
	var (
		sigPath string
		confirm bool
	)
	fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
	fs.StringVar(&sigPath, "sig", "", "optional .sig.json trust envelope file path")
	fs.BoolVar(&confirm, "confirm", false, "confirm sideloading unsigned or operator-supplied bundle")
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("bundle file path argument is required")
	}
	artifactPath := filepath.Clean(fs.Arg(0))
	artifact, err := os.ReadFile(artifactPath) // #nosec G304 -- explicit operator CLI file argument.
	if err != nil {
		return fmt.Errorf("read bundle file: %w", err)
	}
	var envelope []byte
	if strings.TrimSpace(sigPath) != "" {
		envelope, err = os.ReadFile(filepath.Clean(sigPath)) // #nosec G304 -- explicit operator CLI signature file argument.
		if err != nil {
			return fmt.Errorf("read signature file: %w", err)
		}
	}
	mgr, err := openCLIAddonManager(dataDir)
	if err != nil {
		return err
	}
	entry, err := mgr.Sideload(artifact, envelope, confirm)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "staged sideload sha256=%s trust=%s provenance=%s (restart server to apply)\n",
		entry.ArtifactSHA256, entry.Trust.State, entry.Provenance)
	return err
}

func pluginRemoveCommand(args []string, stdout io.Writer) error {
	fs := commandFlagSet("beamfall plugin remove", stdout)
	dataDir := defaultPluginDataDir()
	fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("plugin ID argument is required")
	}
	pluginID := string(plugin.CanonicalID(plugin.ID(strings.TrimSpace(fs.Arg(0)))))
	mgr, err := openCLIAddonManager(dataDir)
	if err != nil {
		return err
	}
	if err := mgr.Remove(plugin.ID(pluginID)); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "staged removal for plugin=%s (restart server to apply)\n", pluginID)
	return err
}

func pluginRollbackCommand(args []string, stdout io.Writer) error {
	fs := commandFlagSet("beamfall plugin rollback", stdout)
	dataDir := defaultPluginDataDir()
	fs.StringVar(&dataDir, "data-dir", dataDir, "data directory")
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	mgr, err := openCLIAddonManager(dataDir)
	if err != nil {
		return err
	}
	count, err := mgr.Rollback()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "staged rollback snapshot entries=%d (restart server to apply)\n", count)
	return err
}

func pluginPackCommand(args []string, stdout io.Writer) error {
	fs := commandFlagSet("beamfall plugin pack", stdout)
	var bundlePath, wasmPath, capsCSV, outPath string
	fs.StringVar(&bundlePath, "bundle", "", "path to validated bundle JSON file")
	fs.StringVar(&wasmPath, "wasm", "", "optional path to compiled plugin.wasm WASI binary")
	fs.StringVar(&capsCSV, "capabilities", "", "comma-separated WASM capabilities (parser,scorer,action,webhook)")
	fs.StringVar(&outPath, "out", "", "output .bfp archive file path")
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if strings.TrimSpace(bundlePath) == "" || strings.TrimSpace(outPath) == "" {
		return errors.New("--bundle and --out are required")
	}
	bundleRaw, err := os.ReadFile(filepath.Clean(bundlePath)) // #nosec G304 -- explicit CLI input file path.
	if err != nil {
		return fmt.Errorf("read bundle JSON: %w", err)
	}
	var bundle plugin.Bundle
	if err := json.Unmarshal(bundleRaw, &bundle); err != nil {
		return fmt.Errorf("decode bundle JSON: %w", err)
	}
	var wasmBytes []byte
	if strings.TrimSpace(wasmPath) != "" {
		wasmBytes, err = os.ReadFile(filepath.Clean(wasmPath)) // #nosec G304 -- explicit CLI input file path.
		if err != nil {
			return fmt.Errorf("read wasm module: %w", err)
		}
	}
	var caps []string
	for _, part := range strings.Split(capsCSV, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			caps = append(caps, trimmed)
		}
	}
	archive, err := plugin.BuildBFP(bundle, wasmBytes, caps)
	if err != nil {
		return err
	}
	cleanedOut := filepath.Clean(outPath)
	if err := os.MkdirAll(filepath.Dir(cleanedOut), 0o750); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	if err := os.WriteFile(cleanedOut, archive, 0o600); err != nil { // #nosec G703 -- explicit operator CLI output path
		return fmt.Errorf("write .bfp archive: %w", err)
	}
	sum := sha256.Sum256(archive)
	pkg, _ := plugin.ParseBFP(archive)
	_, err = fmt.Fprintf(stdout, "packed id=%s version=%s runtime=%s sha256=%s path=%s\n",
		bundle.ID, bundle.Version, pkg.Manifest.Runtime, hex.EncodeToString(sum[:]), cleanedOut)
	return err
}

func pluginExportBuiltinCommand(args []string, stdout io.Writer) error {
	fs := commandFlagSet("beamfall plugin export-builtin", stdout)
	var pluginID, format, outPath string
	fs.StringVar(&pluginID, "id", "", "compiled first-party plugin ID to export")
	fs.StringVar(&format, "format", "bfp", "export format (bfp or json)")
	fs.StringVar(&outPath, "out", "", "output file or directory path")
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	pluginID = strings.TrimSpace(pluginID)
	format = strings.ToLower(strings.TrimSpace(format))
	outPath = strings.TrimSpace(outPath)
	if pluginID == "" || outPath == "" {
		return errors.New("--id and --out are required")
	}
	canonicalID := string(plugin.CanonicalID(plugin.ID(pluginID)))
	var selected *plugin.Bundle
	for _, b := range firstPartyBundles() {
		if string(b.ID) == pluginID || string(b.ID) == canonicalID {
			copyBundle := b
			selected = &copyBundle
			break
		}
	}
	if selected == nil {
		return fmt.Errorf("unknown compiled first-party plugin %q", pluginID)
	}
	var (
		payload []byte
		ext     string
		err     error
	)
	switch format {
	case "bfp", "":
		payload, err = plugin.BuildBFP(*selected, nil, nil)
		ext = ".bfp"
	case "json":
		payload, err = json.MarshalIndent(*selected, "", "  ")
		payload = append(payload, '\n')
		ext = ".json"
	default:
		return fmt.Errorf("unsupported export format %q (expected bfp or json)", format)
	}
	if err != nil {
		return err
	}
	cleanedOut := filepath.Clean(outPath)
	if info, statErr := os.Stat(cleanedOut); statErr == nil && info.IsDir() {
		cleanedOut = filepath.Join(cleanedOut, string(selected.ID)+"-"+selected.Version+ext)
	}
	if err := os.MkdirAll(filepath.Dir(cleanedOut), 0o750); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	if err := os.WriteFile(cleanedOut, payload, 0o600); err != nil {
		return fmt.Errorf("write exported bundle: %w", err)
	}
	sum := sha256.Sum256(payload)
	_, err = fmt.Fprintf(stdout, "exported id=%s version=%s format=%s sha256=%s path=%s\n",
		selected.ID, selected.Version, strings.TrimPrefix(ext, "."), hex.EncodeToString(sum[:]), cleanedOut)
	return err
}
