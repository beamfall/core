package plugin

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/catalogindex"
)

const (
	inventorySchemaVersion = 1
	maxInventoryHistory    = 5
	maxBootStrikes         = 2
)

var (
	ErrInventoryConfirmation = errors.New("plugin inventory requires explicit confirmation")
	ErrInventoryIdentity     = errors.New("plugin inventory identity mismatch")
	ErrInventoryIncompatible = errors.New("plugin inventory SDK incompatible")
	ErrInventoryNotFound     = errors.New("plugin not found in dynamic inventory")
	ErrInventoryNoHistory    = errors.New("no prior plugin inventory snapshot available for rollback")
	ErrInventoryTrust        = errors.New("plugin inventory trust verification failed")
)

type BundleOrigin string

const (
	BundleOriginRegistry   BundleOrigin = "registry"
	BundleOriginSideloaded BundleOrigin = "sideloaded"
)

type StageConfirmation struct {
	Origin         BundleOrigin
	PluginID       ID
	Version        string
	ArtifactSHA256 string
}

type StageBundleRequest struct {
	RegistryID          string
	Artifact            []byte
	Envelope            []byte
	Roots               PluginTrustRoots
	RevokedAuthorKeyIDs []string
	Catalog             *catalogindex.Entry
	Origin              BundleOrigin
	Confirmation        *StageConfirmation
}

type InventoryEntry struct {
	RegistryID     string                `json:"registry_id,omitempty"`
	Artifact       []byte                `json:"artifact"`
	Envelope       []byte                `json:"envelope,omitempty"`
	ArtifactSHA256 string                `json:"artifact_sha256"`
	Trust          PluginTrustAssessment `json:"trust"`
	Provenance     PluginProvenance      `json:"provenance"`
	Origin         BundleOrigin          `json:"origin"`
	Catalog        *catalogindex.Entry   `json:"catalog,omitempty"`
}

type inventoryState struct {
	// The promotion ID survives preflight substitutions and identifies an
	// already-committed staged file after an interrupted cleanup.
	PromotionID   string                   `json:"promotion_id,omitempty"`
	Excluded      []preflightExcludedEntry `json:"excluded,omitempty"`
	SchemaVersion int                      `json:"schema_version"`
	Entries       []InventoryEntry         `json:"entries"`
}

type inventoryHistory struct {
	ForPromotion  string           `json:"for_promotion,omitempty"`
	SchemaVersion int              `json:"schema_version"`
	Snapshots     []inventoryState `json:"snapshots"`
}

// IncompatiblePlugin is an intact inventory entry that Core keeps but does not
// load because its SDK range excludes the plugin SDK Core embeds. A plugin-sdk
// bump leaves such entries behind; staging a compatible version replaces them.
type IncompatiblePlugin struct {
	Bundle   Bundle
	Standing PluginStanding
	reason   string
}

// Reason states the incompatibility or preflight failure for logs and operator surfaces.
func (p IncompatiblePlugin) Reason() string {
	if p.reason != "" {
		return p.reason
	}
	return fmt.Sprintf("plugin %s %s supports plugin SDK [%s, %s]; this server embeds %s",
		p.Bundle.ID, p.Bundle.Version, p.Bundle.SDKFloor, p.Bundle.SDKCeiling, sdk.Version)
}

// WASMPreflightFunc verifies a staged wasm-wasi-v1 package (e.g., compile and
// instantiate with an empty call) before promoting it to active. Returning a
// non-nil error excludes the package as IncompatiblePlugin while retaining its
// data and allowing other plugins to promote.
type WASMPreflightFunc func(mod ActiveWASMModule) error

// RecoveryAlertHandler is invoked when 2-strike crash recovery reverts to
// last-good and quarantines the newly promoted set.
type RecoveryAlertHandler func(alert string, quarantined []InventoryEntry)

// BootRecoveryResult summarizes one BeginBoot crash-recovery check.
type BootRecoveryResult struct {
	Strikes     int
	Reverted    bool
	Quarantined []InventoryEntry
	Alert       string
}

type bootRecoveryRollback struct {
	Target           inventoryState   `json:"target"`
	RemainingHistory []inventoryState `json:"remaining_history,omitempty"`
	Quarantined      []InventoryEntry `json:"quarantined,omitempty"`
	Alert            string           `json:"alert"`
}

type bootRecoveryState struct {
	PromotionID     string                `json:"promotion_id,omitempty"`
	SchemaVersion   int                   `json:"schema_version"`
	PendingPromo    bool                  `json:"pending_promo,omitempty"`
	Consecutive     int                   `json:"consecutive,omitempty"`
	PluginStrikes   map[string]int        `json:"plugin_strikes,omitempty"`
	Quarantined     []InventoryEntry      `json:"quarantined,omitempty"`
	Alert           string                `json:"alert,omitempty"`
	PendingRollback *bootRecoveryRollback `json:"pending_rollback,omitempty"`
}

type preflightExcludedEntry struct {
	Entry  InventoryEntry `json:"entry"`
	Reason string         `json:"reason"`
}

type Inventory struct {
	// Staging and promotion share one read-modify-write transaction, including
	// preflight and cleanup. Live revocation never takes this lock.
	stageMu    sync.Mutex
	sourceFor  func(InventoryEntry) string
	activeMu   sync.RWMutex
	dir        string
	executable []Bundle
	// executableRefs are credential refs executable-owned plugins claim
	// outside their bundles, keyed by plugin.
	executableRefs       map[ID][]string
	trustVerifier        InventoryTrustVerifier
	wasmPreflight        WASMPreflightFunc
	recoveryAlertHandler RecoveryAlertHandler
	active               inventoryState
}

// InventoryTrustVerifier re-assesses a stored inventory entry's artifact and
// envelope against current trust roots and revocations.
type InventoryTrustVerifier func(entry InventoryEntry) PluginTrustAssessment

// InventoryOption configures OpenInventory.
type InventoryOption func(*Inventory)

// WithTrustVerifier configures boot-time trust re-verification for stored
// inventory entries when OpenInventory and inventory validation run.
func WithTrustVerifier(verifier InventoryTrustVerifier) InventoryOption {
	return func(i *Inventory) {
		i.trustVerifier = verifier
	}
}

// WithTrustRootsVerifier configures boot-time trust re-verification using
// AssessPluginTrust against roots and revokedAuthorKeyIDs.
func WithTrustRootsVerifier(roots PluginTrustRoots, revokedAuthorKeyIDs []string) InventoryOption {
	revoked := append([]string(nil), revokedAuthorKeyIDs...)
	return WithTrustVerifier(func(entry InventoryEntry) PluginTrustAssessment {
		return AssessPluginTrust(entry.Artifact, entry.Envelope, roots, revoked)
	})
}

// WithWASMPreflight configures an optional preflight callback invoked before
// promoting any staged wasm-wasi-v1 package to active in Apply.
func WithWASMPreflight(fn WASMPreflightFunc) InventoryOption {
	return func(i *Inventory) {
		i.wasmPreflight = fn
	}
}

// WithRecoveryAlertHandler configures a callback invoked when 2-strike
// crash-recovery auto-revert quarantines a promoted set and raises an alert.
func WithRecoveryAlertHandler(fn RecoveryAlertHandler) InventoryOption {
	return func(i *Inventory) {
		i.recoveryAlertHandler = fn
	}
}

// WithExecutableCredentialRefs records the credential refs executable-owned
// plugins claim outside their bundle declarations, as declared (unscoped): the
// scrobble adapter refs a compiled hook reads from its plugin's server
// credentials (CORE-4278). Another plugin's server setup ref may not name one.
func WithExecutableCredentialRefs(refs map[ID][]string) InventoryOption {
	return func(i *Inventory) {
		i.executableRefs = make(map[ID][]string, len(refs))
		for id, claimed := range refs {
			i.executableRefs[id] = append([]string(nil), claimed...)
		}
	}
}

func OpenInventory(dir string, executable []Bundle, opts ...InventoryOption) (*Inventory, error) {
	state, _, err := readInventoryState(filepath.Join(dir, "last-good.json"))
	if err != nil {
		return nil, fmt.Errorf("load last-good plugin inventory: %w", err)
	}
	inventory := &Inventory{
		dir:        dir,
		executable: append([]Bundle(nil), executable...),
		active:     state,
	}
	for _, opt := range opts {
		opt(inventory)
	}
	if _, _, err := inventory.validate(state); err != nil {
		return nil, fmt.Errorf("validate last-good plugin inventory: %w", err)
	}
	return inventory, nil
}

// Published states are immutable. Live revocation can read a snapshot without
// waiting for a staged package to finish preflight.
func (i *Inventory) snapshot() inventoryState {
	i.activeMu.RLock()
	defer i.activeMu.RUnlock()
	return i.active
}

func (i *Inventory) publish(state inventoryState) {
	i.activeMu.Lock()
	defer i.activeMu.Unlock()
	i.active = state
}

func (i *Inventory) Stage(req StageBundleRequest) (InventoryEntry, error) {
	i.stageMu.Lock()
	defer i.stageMu.Unlock()
	if IsBFP(req.Artifact) {
		pkg, err := ParseBFP(req.Artifact)
		if err != nil {
			return InventoryEntry{}, err
		}
		if pkg.Manifest.Runtime == BFPRuntimeWorker {
			return InventoryEntry{}, fmt.Errorf("%w: worker runtime packages cannot be installed until worker launcher is available", ErrInvalidBFP)
		}
	}
	bundle, err := decodeInventoryBundle(req.Artifact)
	if err != nil {
		return InventoryEntry{}, err
	}
	if err := requireEmbeddedSDK(bundle); err != nil {
		return InventoryEntry{}, err
	}
	digest := sha256.Sum256(req.Artifact)
	digestHex := hex.EncodeToString(digest[:])
	if err := validateStageIdentity(bundle, digestHex, req); err != nil {
		return InventoryEntry{}, err
	}
	assessment := AssessPluginTrust(req.Artifact, req.Envelope, req.Roots, req.RevokedAuthorKeyIDs)
	if err := requireStageConfirmation(bundle, digestHex, assessment, req); err != nil {
		return InventoryEntry{}, err
	}
	entry := InventoryEntry{
		RegistryID:     req.RegistryID,
		Artifact:       append([]byte(nil), req.Artifact...),
		Envelope:       append([]byte(nil), req.Envelope...),
		ArtifactSHA256: digestHex,
		Trust:          assessment,
		Provenance:     inventoryProvenance(req, assessment),
		Origin:         req.Origin,
		Catalog:        cloneCatalogEntry(req.Catalog),
	}
	target, found, err := readInventoryState(i.stagedPath())
	if err != nil {
		return InventoryEntry{}, fmt.Errorf("load staged plugin inventory: %w", err)
	}
	if !found {
		target = cloneInventoryState(i.snapshot())
	}
	if trust := i.effectiveTrust(entry); trust.State == PluginRevoked || trust == revocationUnavailable {
		return InventoryEntry{}, fmt.Errorf("%w: %s", ErrInventoryTrust, trust.Diagnostic)
	}
	target.dropExcluded(bundle.ID)
	target.Entries = upsertInventoryEntry(target.Entries, bundle.ID, entry)
	if _, _, err := i.validate(target); err != nil {
		return InventoryEntry{}, err
	}
	if err := i.saveStaged(target); err != nil {
		return InventoryEntry{}, fmt.Errorf("stage plugin inventory: %w", err)
	}
	return entry, nil
}

// Apply validates and promotes staged declarative bundles. Any candidate error
// returns the prior last-good bundle set plus a warning, so startup can continue.
// The returned set omits incompatible entries; Incompatible lists them.
func (i *Inventory) Apply() ([]Bundle, bool, error) {
	i.stageMu.Lock()
	defer i.stageMu.Unlock()
	current, _, err := i.validate(i.active)
	if err != nil {
		return nil, false, err
	}
	staged, found, err := readInventoryState(i.stagedPath())
	if err != nil {
		return current, false, fmt.Errorf("reject staged plugin inventory: %w", err)
	}
	if !found {
		return current, false, nil
	}
	if staged.PromotionID != "" && staged.PromotionID == i.active.PromotionID {
		return current, false, os.Remove(i.stagedPath())
	}
	// Older servers staged without an ID, so only the contents show that an
	// interrupted promotion already reached the active set.
	legacy := staged.PromotionID == ""
	if legacy && sameEntries(staged.Entries, i.active.Entries) {
		return current, false, os.Remove(i.stagedPath())
	}
	candidate, _, err := i.validate(staged)
	if err != nil {
		return current, false, fmt.Errorf("reject staged plugin inventory: %w", err)
	}
	// Persist an ID before history or last-good can change so every retry
	// sees the same promotion.
	if legacy {
		staged.PromotionID = rand.Text()
		if err := saveInventoryState(i.stagedPath(), staged); err != nil {
			return current, false, fmt.Errorf("identify legacy plugin promotion: %w", err)
		}
	}
	promoted := staged
	var excludedEntries []preflightExcludedEntry
	if i.wasmPreflight != nil {
		promoted, excludedEntries, err = i.preflightStagedWASM(staged)
		if err != nil {
			return current, false, fmt.Errorf("reject staged plugin inventory: %w", err)
		}
		if len(excludedEntries) > 0 {
			candidate, _, err = i.validate(promoted)
			if err != nil {
				return current, false, fmt.Errorf("reject staged plugin inventory: %w", err)
			}
		}
	}
	// Commit failed packages and the running set in the same atomic rename.
	promoted.Excluded = append(staged.Excluded, excludedEntries...)
	if err := i.pushHistory(i.active, staged.PromotionID, legacy); err != nil {
		return current, false, fmt.Errorf("record plugin inventory history: %w", err)
	}
	if err := saveInventoryState(i.activePath(), promoted); err != nil {
		return current, false, fmt.Errorf("promote staged plugin inventory: %w", err)
	}
	i.publish(cloneInventoryState(promoted))
	if err := i.markPendingPromotion(); err != nil {
		return candidate, true, fmt.Errorf("record pending plugin promotion: %w", err)
	}
	if err := os.Remove(i.stagedPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return candidate, true, fmt.Errorf("remove applied plugin inventory: %w", err)
	}
	return candidate, true, nil
}

// Dir returns the filesystem directory backing this inventory.
func (i *Inventory) Dir() string {
	return i.dir
}

// ActiveEntries returns a cloned slice of active dynamic inventory entries.
func (i *Inventory) ActiveEntries() []InventoryEntry {
	entries := i.snapshot().Entries
	out := make([]InventoryEntry, len(entries))
	for idx, entry := range entries {
		cloned := entry
		cloned.Artifact = append([]byte(nil), entry.Artifact...)
		cloned.Envelope = append([]byte(nil), entry.Envelope...)
		cloned.Catalog = cloneCatalogEntry(entry.Catalog)
		out[idx] = cloned
	}
	return out
}

// StagedEntries reads staged.json if present and returns its entries.
func (i *Inventory) StagedEntries() ([]InventoryEntry, bool, error) {
	staged, found, err := readInventoryState(i.stagedPath())
	if err != nil || !found {
		return nil, found, err
	}
	return append([]InventoryEntry(nil), staged.Entries...), true, nil
}

// HistoryCount reports how many prior snapshots are retained in history.json.
func (i *Inventory) HistoryCount() (int, error) {
	hist, err := readInventoryHistory(i.historyPath())
	if err != nil {
		return 0, err
	}
	return len(hist.Snapshots), nil
}

// StageRemove stages removal of one dynamically installed plugin bundle.
// Compiled-in executable plugins cannot be removed via the dynamic inventory and
// return ErrInventoryNotFound.
func (i *Inventory) StageRemove(id ID) error {
	i.stageMu.Lock()
	defer i.stageMu.Unlock()
	target, found, err := readInventoryState(i.stagedPath())
	if err != nil {
		return fmt.Errorf("load staged plugin inventory: %w", err)
	}
	if !found {
		target = cloneInventoryState(i.snapshot())
	}
	filtered := make([]InventoryEntry, 0, len(target.Entries))
	removed := target.dropExcluded(id)
	canonicalTarget := CanonicalID(id)
	for _, entry := range target.Entries {
		bundle, err := decodeInventoryBundle(entry.Artifact)
		if err == nil && (bundle.ID == id || CanonicalID(bundle.ID) == canonicalTarget) {
			removed = true
			continue
		}
		filtered = append(filtered, entry)
	}
	if !removed {
		return ErrInventoryNotFound
	}
	target.Entries = filtered
	if _, _, err := i.validate(target); err != nil {
		return err
	}
	if err := i.saveStaged(target); err != nil {
		return fmt.Errorf("stage plugin removal: %w", err)
	}
	return nil
}

// StageRollback pops the most recent snapshot from history.json and stages it
// into staged.json so the next restart/Apply restores it.
func (i *Inventory) StageRollback() (int, error) {
	i.stageMu.Lock()
	defer i.stageMu.Unlock()
	hist, err := readInventoryHistory(i.historyPath())
	if err != nil {
		return 0, fmt.Errorf("load plugin inventory history: %w", err)
	}
	if len(hist.Snapshots) == 0 {
		return 0, ErrInventoryNoHistory
	}
	prev := cloneInventoryState(hist.Snapshots[len(hist.Snapshots)-1])
	if prev.SchemaVersion == 0 {
		prev.SchemaVersion = inventorySchemaVersion
	}
	hist.Snapshots = hist.Snapshots[:len(hist.Snapshots)-1]
	if _, _, err := i.validate(prev); err != nil {
		return 0, fmt.Errorf("validate rollback snapshot: %w", err)
	}
	if err := i.saveStaged(prev); err != nil {
		return 0, fmt.Errorf("stage plugin rollback: %w", err)
	}
	if err := saveInventoryHistory(i.historyPath(), hist); err != nil {
		return 0, fmt.Errorf("update plugin inventory history: %w", err)
	}
	return len(prev.Entries), nil
}

// Incompatible lists the active inventory entries Core keeps but does not load
// because their SDK range excludes the embedded plugin SDK, as well as any
// staged WASM packages excluded by promotion preflight.
func (i *Inventory) Incompatible() ([]IncompatiblePlugin, error) {
	active := i.snapshot()
	_, incompatible, err := i.validate(active)
	if err != nil {
		return nil, err
	}
	for _, failed := range incompatibleFromExcludedEntries(active.Excluded) {
		if _, active := i.findActiveEntry(failed.Bundle.ID); !active {
			incompatible = append(incompatible, failed)
		}
	}
	return incompatible, nil
}

func (i *Inventory) ActiveStandings() (map[ID]PluginStanding, error) {
	entries := i.snapshot().Entries
	standings := make(map[ID]PluginStanding, len(entries))
	for _, entry := range entries {
		bundle, trust, err := i.checkEntry(entry)
		if err != nil {
			return nil, err
		}
		standings[bundle.ID] = PluginStanding{Provenance: entry.Provenance, TrustState: trust.State}
	}
	return standings, nil
}

// validate checks an inventory state and returns the bundle set Core loads plus
// the entries it keeps without loading. Any integrity failure (schema, digest,
// origin, trust, provenance, bundle declaration, ID or kind collision) fails
// closed. An intact entry whose SDK range excludes the embedded SDK is not an
// integrity failure: it is returned as incompatible so a plugin-sdk bump never
// stops startup or blocks a compatible staged replacement.
func (i *Inventory) validate(state inventoryState) ([]Bundle, []IncompatiblePlugin, error) {
	for _, failed := range state.Excluded {
		if _, err := validateInventoryEntry(failed.Entry); err != nil {
			return nil, nil, err
		}
	}
	if state.SchemaVersion != inventorySchemaVersion {
		return nil, nil, fmt.Errorf("plugin inventory schema %d, want %d", state.SchemaVersion, inventorySchemaVersion)
	}
	executable := normalizedBundleVersions(i.executable)
	recorded := make([]Bundle, 0, len(state.Entries))
	loadable := make([]Bundle, 0, len(state.Entries))
	var incompatible []IncompatiblePlugin
	for _, entry := range state.Entries {
		bundle, trust, err := i.checkEntry(entry)
		if err != nil {
			return nil, nil, err
		}
		recorded = append(recorded, bundle)
		if trust.State == PluginRevoked || trust == revocationUnavailable {
			reason := "plugin author key revoked"
			if trust == revocationUnavailable {
				reason = "plugin revocation cache could not be verified"
			}
			incompatible = append(incompatible, IncompatiblePlugin{
				Bundle: bundle, Standing: PluginStanding{Provenance: entry.Provenance, TrustState: trust.State},
				reason: reason,
			})
			continue
		}
		if !sdk.CompatibleWithSDK(bundle, sdk.Version) {
			incompatible = append(incompatible, IncompatiblePlugin{
				Bundle:   bundle,
				Standing: PluginStanding{Provenance: entry.Provenance, TrustState: entry.Trust.State},
			})
			continue
		}
		loadable = append(loadable, bundle)
	}
	// Incompatible entries still hold their plugin ID and kind names: they are
	// part of the recorded inventory and come back once replaced.
	if err := validateInventoryAdditions(executable, recorded, state.Entries, i.executableRefs); err != nil {
		return nil, nil, err
	}
	// The executable-owned set is compiled in, so an SDK mismatch there is a
	// build defect and stays fatal.
	for _, bundle := range executable {
		if err := requireEmbeddedSDK(bundle); err != nil {
			return nil, nil, err
		}
	}
	bundles := append(executable, loadable...)
	if _, err := NewRegistry(bundles); err != nil {
		return nil, nil, err
	}
	return bundles, incompatible, nil
}

// validateInventoryAdditions preserves the executable set as composed. Only
// independent first-party registry bundles may share a kind, and
// only with one another. An extension and its parent must always reach the
// SDK together, even if the claimed parent declares no extension points.
func validateInventoryAdditions(executable, staged []Bundle, entries []InventoryEntry, executableRefs map[ID][]string) error {
	type kindShape struct {
		archetype, ordering string
		orphanGC            bool
	}
	type owner struct {
		id     ID
		shape  kindShape
		shared bool
	}
	seen := make(map[ID]bool)
	kinds := make(map[string]owner)
	// Store indexes are keyed by bare (kind, field), even across plugins.
	// Retain every claim: a third owner may repeat a field the second omits.
	type fieldKey struct{ kind, name string }
	type fieldShape struct {
		fieldType string
		sensitive bool
	}
	fields := make(map[fieldKey]fieldShape)
	for _, b := range executable {
		seen[b.ID] = true
		for _, k := range b.EntityKinds {
			kinds[k.Name] = owner{id: b.ID}
		}
	}
	parents := make(map[ID]bool)
	for _, b := range staged {
		if b.Extends != nil {
			parents[b.Extends.ParentPluginID] = true
		}
	}
	// Every artifact has already passed per-bundle validation. Keep all
	// graph participants and ordinary bundles under SDK set validation.
	var strict []Bundle
	for i, b := range staged {
		if seen[b.ID] {
			return fmt.Errorf("plugin %s: duplicate plugin ID across bundles", b.ID)
		}
		seen[b.ID] = true
		e := entries[i]
		// Ownership survives SDK changes. Stage checks compatibility for
		// new artifacts and validate omits incompatible owners at load time.
		shared := e.Origin == BundleOriginRegistry && e.Trust.State == PluginTrusted && e.Provenance == ProvenanceFirstParty &&
			b.Extends == nil && len(b.ExtensionPoints) == 0 && !parents[b.ID]
		if !shared {
			strict = append(strict, b)
		}
		for _, k := range b.EntityKinds {
			shape := kindShape{k.Archetype, k.OrderingSourceField, k.OrphanPolicy == "gc"}
			if prev, ok := kinds[k.Name]; ok && (!prev.shared || !shared || prev.shape != shape) {
				return fmt.Errorf("entity kind %q is declared by both plugin %s and plugin %s; kind names are a global namespace", k.Name, prev.id, b.ID)
			}
			kinds[k.Name] = owner{id: b.ID, shape: shape, shared: shared}
			for _, f := range k.Fields {
				key := fieldKey{k.Name, f.Name}
				shape := fieldShape{f.Type, f.Sensitive}
				if prev, ok := fields[key]; ok && prev != shape {
					return fmt.Errorf("plugin %s: shared field %s.%s must agree on type and sensitivity", b.ID, k.Name, f.Name)
				}
				fields[key] = shape
			}
		}
	}
	if err := sdk.ValidateBundles(strict); err != nil {
		return err
	}
	return validateSetupCredentialRefClaims(executable, staged, executableRefs)
}

func (i *Inventory) effectiveTrust(entry InventoryEntry) PluginTrustAssessment {
	if i.trustVerifier != nil && entry.Trust.State != PluginRevoked {
		return i.trustVerifier(entry)
	}
	return entry.Trust
}

func (i *Inventory) checkEntry(entry InventoryEntry) (Bundle, PluginTrustAssessment, error) {
	bundle, err := validateInventoryEntry(entry)
	if err != nil {
		return Bundle{}, PluginTrustAssessment{}, err
	}
	trust := i.effectiveTrust(entry)
	if trust != entry.Trust && trust.State != PluginRevoked && trust != revocationUnavailable {
		return Bundle{}, trust, fmt.Errorf("%w: stored trust %q does not match re-verified trust %q", ErrInventoryTrust, entry.Trust.State, trust.State)
	}
	return bundle, trust, nil
}

func validateInventoryEntry(entry InventoryEntry) (Bundle, error) {
	if IsBFP(entry.Artifact) {
		pkg, err := ParseBFP(entry.Artifact)
		if err != nil {
			return Bundle{}, err
		}
		if pkg.Manifest.Runtime == BFPRuntimeWorker {
			return Bundle{}, fmt.Errorf("%w: worker runtime packages cannot be installed until worker launcher is available", ErrInvalidBFP)
		}
	}
	bundle, err := decodeInventoryBundle(entry.Artifact)
	if err != nil {
		return Bundle{}, err
	}
	digest := sha256.Sum256(entry.Artifact)
	if entry.ArtifactSHA256 != hex.EncodeToString(digest[:]) {
		return Bundle{}, fmt.Errorf("%w: stored artifact digest", ErrInventoryIdentity)
	}
	if entry.Origin != BundleOriginRegistry && entry.Origin != BundleOriginSideloaded {
		return Bundle{}, fmt.Errorf("plugin inventory has unknown origin %q", entry.Origin)
	}
	if entry.Trust.State != PluginTrusted && entry.Trust.State != PluginTampered &&
		entry.Trust.State != PluginRevoked && entry.Trust.State != PluginUnrecognized &&
		entry.Trust.State != PluginUnsigned {
		return Bundle{}, fmt.Errorf("plugin inventory has unknown trust state %q", entry.Trust.State)
	}
	if entry.Trust != trustAssessment(entry.Trust.State) {
		return Bundle{}, fmt.Errorf("plugin inventory trust diagnostic does not match state %q", entry.Trust.State)
	}
	if !validInventoryProvenance(entry) {
		return Bundle{}, fmt.Errorf("plugin inventory provenance %q is invalid for %s origin with %s trust", entry.Provenance, entry.Origin, entry.Trust.State)
	}
	return bundle, nil
}

func decodeInventoryBundle(raw []byte) (Bundle, error) {
	if IsBFP(raw) {
		pkg, err := ParseBFP(raw)
		if err != nil {
			return Bundle{}, err
		}
		return pkg.Bundle, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var bundle Bundle
	if err := decoder.Decode(&bundle); err != nil {
		return Bundle{}, fmt.Errorf("decode serialized plugin bundle: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Bundle{}, errors.New("decode serialized plugin bundle: trailing JSON")
	}
	if err := sdk.ValidateBundle(bundle); err != nil {
		return Bundle{}, err
	}
	return bundle, nil
}

// RegistrySigner is the authority for an installed module, independent of
// subsequent replacements with the same plugin ID.
type RegistrySigner struct {
	RegistryID  string
	AuthorKeyID string
}

func (i *Inventory) signer(entry InventoryEntry) RegistrySigner {
	var env countersignedArtifact
	if entry.Origin != BundleOriginRegistry || decodeTrustEnvelope(entry.Envelope, &env) != nil {
		return RegistrySigner{}
	}
	id := entry.RegistryID
	if id == "" && i.sourceFor != nil {
		id = i.sourceFor(entry)
	}
	return RegistrySigner{RegistryID: id, AuthorKeyID: env.AuthorSigned.Manifest.AuthorKeyID}
}

func (i *Inventory) blocked(entry InventoryEntry) bool {
	trust := i.effectiveTrust(entry)
	return trust.State == PluginRevoked || trust != entry.Trust
}

// ActiveWASMModule holds one SDK-compatible verified WASI plugin package from
// the active dynamic inventory.
type ActiveWASMModule struct {
	Signer    RegistrySigner
	Bundle    Bundle
	Manifest  BFPManifest
	WasmBytes []byte
}

// ActiveWASMModules returns verified WASI modules from the active dynamic
// inventory whose declared Bundle SDK range is compatible with sdk.Version.
func (i *Inventory) ActiveWASMModules() ([]ActiveWASMModule, error) {
	modules := make([]ActiveWASMModule, 0)
	for _, entry := range i.snapshot().Entries {
		if !IsBFP(entry.Artifact) || i.blocked(entry) {
			continue
		}
		pkg, err := ParseBFP(entry.Artifact)
		if err != nil {
			return nil, err
		}
		if pkg.Manifest.Runtime != BFPRuntimeWasmWASIV1 {
			continue
		}
		if !sdk.CompatibleWithSDK(pkg.Bundle, sdk.Version) {
			continue
		}
		modules = append(modules, ActiveWASMModule{
			Signer:    i.signer(entry),
			Bundle:    pkg.Bundle,
			Manifest:  pkg.Manifest,
			WasmBytes: pkg.WasmBytes,
		})
	}
	return modules, nil
}

// ActiveDeclarativeDigests maps each SDK-compatible active inventory plugin
// that is not a WASI module (skins and other declarative bundles) to its
// artifact digest, so a hot reload can report which of them went live.
func (i *Inventory) ActiveDeclarativeDigests() (map[ID]string, error) {
	out := make(map[ID]string)
	for _, entry := range i.snapshot().Entries {
		if i.blocked(entry) {
			continue
		}
		bundle, err := decodeInventoryBundle(entry.Artifact)
		if err != nil {
			return nil, err
		}
		if IsBFP(entry.Artifact) {
			pkg, err := ParseBFP(entry.Artifact)
			if err != nil {
				return nil, err
			}
			if pkg.Manifest.Runtime != BFPRuntimeDeclarative {
				continue
			}
		}
		if !sdk.CompatibleWithSDK(bundle, sdk.Version) {
			continue
		}
		out[bundle.ID] = entry.ArtifactSHA256
	}
	return out, nil
}

// requireEmbeddedSDK rejects a bundle whose SDK range excludes the embedded
// plugin SDK. Staging applies it to every new artifact.
func requireEmbeddedSDK(bundle Bundle) error {
	if !sdk.CompatibleWithSDK(bundle, sdk.Version) {
		return fmt.Errorf("%w: plugin %s supports SDK [%s,%s], Core embeds %s",
			ErrInventoryIncompatible, bundle.ID, bundle.SDKFloor, bundle.SDKCeiling, sdk.Version)
	}
	return nil
}

func validateStageIdentity(bundle Bundle, digest string, req StageBundleRequest) error {
	if req.Origin != BundleOriginRegistry && req.Origin != BundleOriginSideloaded {
		return fmt.Errorf("plugin inventory has unknown origin %q", req.Origin)
	}
	if req.Origin == BundleOriginRegistry {
		if req.Catalog == nil {
			return fmt.Errorf("%w: registry bundle has no verified catalog entry", ErrInventoryIdentity)
		}
		if req.Catalog.PluginID != string(bundle.ID) || req.Catalog.Version != bundle.Version ||
			req.Catalog.SDKFloor != bundle.SDKFloor || req.Catalog.SDKCeiling != bundle.SDKCeiling ||
			req.Catalog.ArtifactSHA256 != digest {
			return fmt.Errorf("%w: catalog, artifact, and bundle differ", ErrInventoryIdentity)
		}
	}
	if len(req.Envelope) > 0 {
		var envelope countersignedArtifact
		if decodeTrustEnvelope(req.Envelope, &envelope) == nil {
			manifest := envelope.AuthorSigned.Manifest
			if manifest.PluginID != string(bundle.ID) || manifest.Version != bundle.Version || manifest.ArtifactSHA256 != digest {
				return fmt.Errorf("%w: trust envelope, artifact, and bundle differ", ErrInventoryIdentity)
			}
		}
	}
	return nil
}

func requireStageConfirmation(bundle Bundle, digest string, assessment PluginTrustAssessment, req StageBundleRequest) error {
	if assessment.State == PluginTrusted && req.Origin != BundleOriginSideloaded {
		return nil
	}
	confirmation := req.Confirmation
	if confirmation == nil || confirmation.Origin != req.Origin || confirmation.PluginID != bundle.ID ||
		confirmation.Version != bundle.Version || confirmation.ArtifactSHA256 != digest {
		return fmt.Errorf("%w: bind origin, plugin id, version, and artifact digest", ErrInventoryConfirmation)
	}
	return nil
}

func inventoryProvenance(req StageBundleRequest, assessment PluginTrustAssessment) PluginProvenance {
	path := loadPathSideloaded
	if req.Origin == BundleOriginRegistry {
		path = loadPathRegistryThirdParty
		var envelope countersignedArtifact
		if decodeTrustEnvelope(req.Envelope, &envelope) == nil {
			if _, firstParty := req.Roots.FirstPartyAuthorKeyIDs[envelope.AuthorSigned.Manifest.AuthorKeyID]; firstParty {
				path = loadPathRegistryFirstParty
			}
		}
	}
	return derivePluginProvenance(path, assessment.State)
}

func validInventoryProvenance(entry InventoryEntry) bool {
	if entry.Origin == BundleOriginSideloaded {
		return entry.Provenance == ProvenanceSideloaded
	}
	if !authenticatedPluginTrustState(entry.Trust.State) {
		return entry.Provenance == ProvenanceSideloaded
	}
	return entry.Provenance == ProvenanceFirstParty || entry.Provenance == ProvenanceThirdParty
}

func readInventoryState(path string) (inventoryState, bool, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- path is composed only by this package from its own inventory directory and fixed filenames (last-good.json / staged.json).
	if errors.Is(err, os.ErrNotExist) {
		return inventoryState{SchemaVersion: inventorySchemaVersion}, false, nil
	}
	if err != nil {
		return inventoryState{}, false, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var state inventoryState
	if err := decoder.Decode(&state); err != nil {
		return inventoryState{}, true, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return inventoryState{}, true, errors.New("plugin inventory has trailing JSON")
	}
	return state, true, nil
}

func saveInventoryState(path string, state inventoryState) error {
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeStateFile(path, raw)
}

func upsertInventoryEntry(entries []InventoryEntry, id ID, replacement InventoryEntry) []InventoryEntry {
	out := append([]InventoryEntry(nil), entries...)
	for index, entry := range out {
		bundle, err := decodeInventoryBundle(entry.Artifact)
		if err == nil && bundle.ID == id {
			out[index] = replacement
			return out
		}
	}
	return append(out, replacement)
}

func (i *Inventory) saveStaged(state inventoryState) error {
	state.PromotionID = rand.Text()
	return saveInventoryState(i.stagedPath(), state)
}

func (s *inventoryState) dropExcluded(id ID) bool {
	kept := s.Excluded[:0]
	for _, item := range s.Excluded {
		b, err := decodeInventoryBundle(item.Entry.Artifact)
		if err != nil || CanonicalID(b.ID) != CanonicalID(id) {
			kept = append(kept, item)
		}
	}
	removed := len(kept) != len(s.Excluded)
	s.Excluded = kept
	return removed
}

func cloneInventoryState(state inventoryState) inventoryState {
	state.Entries = append([]InventoryEntry(nil), state.Entries...)
	state.Excluded = append([]preflightExcludedEntry(nil), state.Excluded...)
	return state
}

func cloneCatalogEntry(entry *catalogindex.Entry) *catalogindex.Entry {
	if entry == nil {
		return nil
	}
	cloned := *entry
	cloned.Legal.Notices = append([]catalogindex.Notice(nil), entry.Legal.Notices...)
	return &cloned
}

func (i *Inventory) pushHistory(prev inventoryState, promotionID string, legacy bool) error {
	hist, err := readInventoryHistory(i.historyPath())
	if err != nil {
		return err
	}
	if hist.ForPromotion == promotionID {
		return nil
	}
	hist.ForPromotion = promotionID
	// An older server may have recorded this snapshot before it stopped.
	if n := len(hist.Snapshots); legacy && n > 0 && sameEntries(hist.Snapshots[n-1].Entries, prev.Entries) {
		return saveInventoryHistory(i.historyPath(), hist)
	}
	snap := cloneInventoryState(prev)
	if snap.SchemaVersion == 0 {
		snap.SchemaVersion = inventorySchemaVersion
	}
	hist.SchemaVersion = inventorySchemaVersion
	hist.Snapshots = append(hist.Snapshots, snap)
	if len(hist.Snapshots) > maxInventoryHistory {
		hist.Snapshots = append([]inventoryState(nil), hist.Snapshots[len(hist.Snapshots)-maxInventoryHistory:]...)
	}
	return saveInventoryHistory(i.historyPath(), hist)
}

func readInventoryHistory(path string) (inventoryHistory, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- path is composed only by this package from its own inventory directory and fixed filename history.json.
	if errors.Is(err, os.ErrNotExist) {
		return inventoryHistory{SchemaVersion: inventorySchemaVersion}, nil
	}
	if err != nil {
		return inventoryHistory{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var hist inventoryHistory
	if err := decoder.Decode(&hist); err != nil {
		return inventoryHistory{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return inventoryHistory{}, errors.New("plugin inventory history has trailing JSON")
	}
	if hist.SchemaVersion != inventorySchemaVersion {
		return inventoryHistory{}, fmt.Errorf("plugin inventory history schema %d, want %d", hist.SchemaVersion, inventorySchemaVersion)
	}
	return hist, nil
}

func saveInventoryHistory(path string, hist inventoryHistory) error {
	raw, err := json.MarshalIndent(hist, "", "  ")
	if err != nil {
		return err
	}
	return writeStateFile(path, raw)
}

func (i *Inventory) activePath() string   { return filepath.Join(i.dir, "last-good.json") }
func (i *Inventory) stagedPath() string   { return filepath.Join(i.dir, "staged.json") }
func (i *Inventory) historyPath() string  { return filepath.Join(i.dir, "history.json") }
func (i *Inventory) recoveryPath() string { return filepath.Join(i.dir, "boot-recovery.json") }

func incompatibleFromExcludedEntries(entries []preflightExcludedEntry) []IncompatiblePlugin {
	if len(entries) == 0 {
		return nil
	}
	out := make([]IncompatiblePlugin, 0, len(entries))
	for _, item := range entries {
		bundle, err := decodeInventoryBundle(item.Entry.Artifact)
		if err != nil {
			continue
		}
		out = append(out, IncompatiblePlugin{
			Bundle:   bundle,
			Standing: PluginStanding{Provenance: item.Entry.Provenance, TrustState: item.Entry.Trust.State},
			reason:   item.Reason,
		})
	}
	return out
}

func (i *Inventory) findActiveEntry(id ID) (InventoryEntry, bool) {
	for _, entry := range i.snapshot().Entries {
		bundle, err := decodeInventoryBundle(entry.Artifact)
		if err == nil && bundle.ID == id {
			return entry, true
		}
	}
	return InventoryEntry{}, false
}

func (i *Inventory) preflightStagedWASM(staged inventoryState) (inventoryState, []preflightExcludedEntry, error) {
	promoted := inventoryState{
		PromotionID:   staged.PromotionID,
		SchemaVersion: staged.SchemaVersion,
		Entries:       make([]InventoryEntry, 0, len(staged.Entries)),
	}
	var excluded []preflightExcludedEntry
	for _, entry := range staged.Entries {
		if !IsBFP(entry.Artifact) || i.blocked(entry) {
			promoted.Entries = append(promoted.Entries, entry)
			continue
		}
		pkg, err := ParseBFP(entry.Artifact)
		if err != nil {
			return inventoryState{}, nil, err
		}
		if pkg.Manifest.Runtime != BFPRuntimeWasmWASIV1 || !sdk.CompatibleWithSDK(pkg.Bundle, sdk.Version) {
			promoted.Entries = append(promoted.Entries, entry)
			continue
		}
		mod := ActiveWASMModule{
			Bundle:    pkg.Bundle,
			Manifest:  pkg.Manifest,
			WasmBytes: pkg.WasmBytes,
		}
		if preflightErr := i.wasmPreflight(mod); preflightErr != nil {
			reason := fmt.Sprintf("plugin %s %s failed WASM promotion preflight: %v", pkg.Bundle.ID, pkg.Bundle.Version, preflightErr)
			excluded = append(excluded, preflightExcludedEntry{
				Entry:  entry,
				Reason: reason,
			})
			// Preserve a previously active version of the same plugin if an update failed preflight.
			if prior, ok := i.findActiveEntry(pkg.Bundle.ID); ok {
				promoted.Entries = append(promoted.Entries, prior)
			}
			continue
		}
		promoted.Entries = append(promoted.Entries, entry)
	}
	return promoted, excluded, nil
}

// BeginBoot records a boot/load attempt after a promotion. After 2 consecutive
// abnormal exits (BeginBoot calls without MarkBootHealthy) following a
// promotion, it reverts last-good.json to the prior snapshot, quarantines the
// newly promoted set, and raises a Console health alert.
func (i *Inventory) BeginBoot() (BootRecoveryResult, error) {
	i.stageMu.Lock()
	defer i.stageMu.Unlock()
	state, err := readBootRecoveryState(i.recoveryPath())
	if err != nil {
		return BootRecoveryResult{}, fmt.Errorf("load plugin boot recovery state: %w", err)
	}
	if state.PendingRollback != nil {
		return i.completePendingRollback(&state)
	}
	// The active rename may have completed just before a crash prevented
	// recording the promotion. Recover it before counting this boot.
	if i.active.PromotionID != "" && state.PromotionID != i.active.PromotionID {
		state.PromotionID = i.active.PromotionID
		state.PendingPromo = true
		state.Consecutive = 0
	}
	if !state.PendingPromo {
		return BootRecoveryResult{
			Strikes:     state.Consecutive,
			Quarantined: cloneInventoryEntries(state.Quarantined),
			Alert:       state.Alert,
		}, nil
	}
	state.Consecutive++
	if state.PluginStrikes == nil {
		state.PluginStrikes = make(map[string]int)
	}
	for _, entry := range i.active.Entries {
		if bundle, err := decodeInventoryBundle(entry.Artifact); err == nil {
			state.PluginStrikes[pluginStrikeKey(bundle.ID, bundle.Version)]++
		}
	}
	if state.Consecutive < maxBootStrikes {
		if err := saveBootRecoveryState(i.recoveryPath(), state); err != nil {
			return BootRecoveryResult{}, fmt.Errorf("save plugin boot recovery state: %w", err)
		}
		return BootRecoveryResult{
			Strikes:     state.Consecutive,
			Quarantined: cloneInventoryEntries(state.Quarantined),
			Alert:       state.Alert,
		}, nil
	}

	hist, err := readInventoryHistory(i.historyPath())
	if err != nil {
		return BootRecoveryResult{}, fmt.Errorf("load plugin inventory history for crash recovery: %w", err)
	}
	prev := inventoryState{SchemaVersion: inventorySchemaVersion}
	var remainingHistory []inventoryState
	if len(hist.Snapshots) > 0 {
		prev = cloneInventoryState(hist.Snapshots[len(hist.Snapshots)-1])
		if prev.SchemaVersion == 0 {
			prev.SchemaVersion = inventorySchemaVersion
		}
		remainingHistory = append([]inventoryState(nil), hist.Snapshots[:len(hist.Snapshots)-1]...)
	}
	if _, _, err := i.validate(prev); err != nil {
		return BootRecoveryResult{}, fmt.Errorf("validate last-good snapshot during crash recovery: %w", err)
	}
	quarantined := diffPromotedEntries(prev.Entries, i.active.Entries)
	if len(quarantined) == 0 && len(i.active.Entries) > 0 {
		quarantined = cloneInventoryEntries(i.active.Entries)
	}
	alert := fmt.Sprintf("reverted plugin inventory to last-good after %d consecutive boot crashes; %d newly promoted plugin(s) quarantined",
		maxBootStrikes, len(quarantined))

	// Persist the rollback intent and clear PendingPromo BEFORE mutating
	// last-good.json or history.json so an interrupted write resumes
	// idempotently without popping a second history snapshot.
	state.PendingPromo = false
	state.Consecutive = 0
	state.PendingRollback = &bootRecoveryRollback{
		Target:           prev,
		RemainingHistory: remainingHistory,
		Quarantined:      cloneInventoryEntries(quarantined),
		Alert:            alert,
	}
	if err := saveBootRecoveryState(i.recoveryPath(), state); err != nil {
		return BootRecoveryResult{}, fmt.Errorf("save plugin boot recovery rollback intent: %w", err)
	}
	return i.completePendingRollback(&state)
}

func (i *Inventory) completePendingRollback(state *bootRecoveryState) (BootRecoveryResult, error) {
	rb := state.PendingRollback
	if rb == nil {
		return BootRecoveryResult{}, nil
	}
	target := cloneInventoryState(rb.Target)
	if target.SchemaVersion == 0 {
		target.SchemaVersion = inventorySchemaVersion
	}
	// Never resurrect a quarantined promotion via a leftover staged file.
	if staged, found, err := readInventoryState(i.stagedPath()); err != nil {
		return BootRecoveryResult{}, err
	} else if found && staged.PromotionID != "" && staged.PromotionID == state.PromotionID {
		if err := os.Remove(i.stagedPath()); err != nil {
			return BootRecoveryResult{}, err
		}
	}
	if err := saveInventoryState(i.activePath(), target); err != nil {
		return BootRecoveryResult{}, fmt.Errorf("revert plugin inventory to last-good: %w", err)
	}
	hist := inventoryHistory{
		SchemaVersion: inventorySchemaVersion,
		Snapshots:     rb.RemainingHistory,
	}
	if err := saveInventoryHistory(i.historyPath(), hist); err != nil {
		return BootRecoveryResult{}, fmt.Errorf("update plugin inventory history during crash recovery: %w", err)
	}
	i.publish(target)
	state.PromotionID = target.PromotionID

	state.PendingPromo = false
	state.Consecutive = 0
	state.PendingRollback = nil
	state.Quarantined = append(state.Quarantined, cloneInventoryEntries(rb.Quarantined)...)
	state.Alert = rb.Alert
	if err := saveBootRecoveryState(i.recoveryPath(), *state); err != nil {
		return BootRecoveryResult{}, fmt.Errorf("save plugin boot recovery state: %w", err)
	}
	if i.recoveryAlertHandler != nil {
		i.recoveryAlertHandler(rb.Alert, cloneInventoryEntries(rb.Quarantined))
	}
	return BootRecoveryResult{
		Strikes:     maxBootStrikes,
		Reverted:    true,
		Quarantined: cloneInventoryEntries(rb.Quarantined),
		Alert:       rb.Alert,
	}, nil
}

// MarkBootHealthy clears the pending-promotion strike counter after a healthy
// boot completes.
func (i *Inventory) MarkBootHealthy() error {
	state, err := readBootRecoveryState(i.recoveryPath())
	if err != nil {
		return fmt.Errorf("load plugin boot recovery state: %w", err)
	}
	state.PendingPromo = false
	state.Consecutive = 0
	for _, entry := range i.active.Entries {
		if bundle, err := decodeInventoryBundle(entry.Artifact); err == nil {
			delete(state.PluginStrikes, pluginStrikeKey(bundle.ID, bundle.Version))
		}
	}
	if err := saveBootRecoveryState(i.recoveryPath(), state); err != nil {
		return fmt.Errorf("save plugin boot recovery state: %w", err)
	}
	return nil
}

// QuarantinedEntries returns all entries quarantined by crash-recovery auto-revert.
func (i *Inventory) QuarantinedEntries() ([]InventoryEntry, error) {
	state, err := readBootRecoveryState(i.recoveryPath())
	if err != nil {
		return nil, err
	}
	return cloneInventoryEntries(state.Quarantined), nil
}

// RecoveryAlert returns the active Console health alert raised by crash recovery,
// or an empty string if none is active.
func (i *Inventory) RecoveryAlert() (string, error) {
	state, err := readBootRecoveryState(i.recoveryPath())
	if err != nil {
		return "", err
	}
	return state.Alert, nil
}

// AcknowledgeRecoveryAlert clears the active crash-recovery Console health alert.
func (i *Inventory) AcknowledgeRecoveryAlert() error {
	state, err := readBootRecoveryState(i.recoveryPath())
	if err != nil {
		return err
	}
	state.Alert = ""
	return saveBootRecoveryState(i.recoveryPath(), state)
}

// PluginStrikes returns the recorded boot-crash strike count for pluginID@version.
func (i *Inventory) PluginStrikes(pluginID ID, version string) (int, error) {
	state, err := readBootRecoveryState(i.recoveryPath())
	if err != nil {
		return 0, err
	}
	return state.PluginStrikes[pluginStrikeKey(pluginID, version)], nil
}

func (i *Inventory) markPendingPromotion() error {
	state, err := readBootRecoveryState(i.recoveryPath())
	if err != nil {
		return err
	}
	state.SchemaVersion = inventorySchemaVersion
	state.PromotionID = i.active.PromotionID
	state.PendingPromo = true
	state.Consecutive = 0
	return saveBootRecoveryState(i.recoveryPath(), state)
}

func sameEntries(a, b []InventoryEntry) bool {
	return slices.EqualFunc(a, b, func(x, y InventoryEntry) bool {
		return x.ArtifactSHA256 == y.ArtifactSHA256 && bytes.Equal(x.Envelope, y.Envelope)
	})
}

func pluginStrikeKey(id ID, version string) string {
	return string(id) + "@" + version
}

func diffPromotedEntries(prev, next []InventoryEntry) []InventoryEntry {
	prevDigests := make(map[string]struct{}, len(prev))
	for _, entry := range prev {
		prevDigests[entry.ArtifactSHA256] = struct{}{}
	}
	var added []InventoryEntry
	for _, entry := range next {
		if _, existed := prevDigests[entry.ArtifactSHA256]; !existed {
			added = append(added, entry)
		}
	}
	return cloneInventoryEntries(added)
}

func cloneInventoryEntries(entries []InventoryEntry) []InventoryEntry {
	if len(entries) == 0 {
		return nil
	}
	out := make([]InventoryEntry, len(entries))
	for idx, entry := range entries {
		cloned := entry
		cloned.Artifact = append([]byte(nil), entry.Artifact...)
		cloned.Envelope = append([]byte(nil), entry.Envelope...)
		cloned.Catalog = cloneCatalogEntry(entry.Catalog)
		out[idx] = cloned
	}
	return out
}

func readBootRecoveryState(path string) (bootRecoveryState, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- path is composed only by this package from its own inventory directory and fixed filename boot-recovery.json.
	if errors.Is(err, os.ErrNotExist) {
		return bootRecoveryState{SchemaVersion: inventorySchemaVersion}, nil
	}
	if err != nil {
		return bootRecoveryState{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var state bootRecoveryState
	if err := decoder.Decode(&state); err != nil {
		return bootRecoveryState{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return bootRecoveryState{}, errors.New("plugin boot recovery state has trailing JSON")
	}
	if state.SchemaVersion != inventorySchemaVersion {
		return bootRecoveryState{}, fmt.Errorf("plugin boot recovery schema %d, want %d", state.SchemaVersion, inventorySchemaVersion)
	}
	return state, nil
}

func saveBootRecoveryState(path string, state bootRecoveryState) error {
	if state.SchemaVersion == 0 {
		state.SchemaVersion = inventorySchemaVersion
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeStateFile(path, raw)
}
