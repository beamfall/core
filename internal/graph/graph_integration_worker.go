//go:build !beamfall_appstore

package graph

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/plugin/wasmrt"
	"github.com/beamfall/core/internal/store"
)

// ADR-0058 / ADR-0070 third-party Integration Worker Plugin Surface (the graph
// half). The Console reads server-declared worker state, grant-approval state,
// and the Update Source, and requests server-owned lifecycle actions. All data
// here is server-declared (no downloaded plugin UI ever crosses the wire — the
// client renders native controls from this data, ADR-0058). Manager-gated in
// execute() like the rest of the Console config surface.

// IntegrationLifecycle is the seam to the ADR-0058 server-owned lifecycle
// controller (internal/integrationhost.Lifecycle). The composition root wires
// it; the graph layer calls it for actions whose server-side effect (the
// permission-expansion re-approval rule on apply-update) lives in the runtime,
// not the graph. Defined at the consumer.
type IntegrationLifecycle interface {
	ApplyUpdate(ctx context.Context, pluginID string) error
}

type integrationUpdateController interface {
	CheckUpdate(ctx context.Context, pluginID string) (integrationhost.VerifiedUpdateCandidate, error)
	StageUpdate(ctx context.Context, pluginID string) (integrationhost.VerifiedUpdateCandidate, error)
}

type integrationOutboundController interface {
	OutboundPolicy(ctx context.Context, pluginID string) (plugin.OutboundPolicy, bool, error)
	ApproveOutboundOrigin(ctx context.Context, pluginID, origin string) error
	RevokeOutboundOrigin(ctx context.Context, pluginID, origin string) error
}

type integrationLocalOutboundController interface {
	ApproveLocalOutboundOrigin(ctx context.Context, pluginID, origin string) error
	RevokeLocalOutboundOrigin(ctx context.Context, pluginID, origin string) error
}

type integrationWorkerRestarter interface {
	RestartWorker(ctx context.Context, pluginID string) error
}

type pluginLifecycleActionHandler func(*Handler, context.Context, auth.Scope, request, string) (PluginWorkerInfo, error)

func pluginLifecycleActionHandlers() map[string]pluginLifecycleActionHandler {
	return map[string]pluginLifecycleActionHandler{
		integrationhost.ActionApplyUpdate:    pluginLifecycleApplyUpdate,
		integrationhost.ActionCheckUpdate:    pluginLifecycleCheckUpdate,
		integrationhost.ActionDisable:        pluginLifecycleDisable,
		integrationhost.ActionRestartWorker:  pluginLifecycleRestartWorker,
		integrationhost.ActionRunAction:      pluginLifecycleRunAction,
		integrationhost.ActionStageUpdate:    pluginLifecycleStageUpdate,
		integrationhost.ActionTestConnection: pluginLifecycleTestConnection,
	}
}

func advertisedPluginLifecycleActions() []string {
	handlers := pluginLifecycleActionHandlers()
	actions := make([]string, 0, len(handlers))
	for action := range handlers {
		actions = append(actions, action)
	}
	sort.Strings(actions)
	return actions
}

// SetIntegrationActionRunner wires the worker transport used by run-action.
func (h *Handler) SetIntegrationActionRunner(r integrationhost.ActionRunner) {
	h.integrationActionRunner = r
}

// PluginOutboundOriginInfo surfaces one manifest-declared outbound origin and
// whether the operator currently approves requests to it.
type PluginOutboundOriginInfo struct {
	Origin   string `json:"origin"`
	Approved bool   `json:"approved"`
}

// PluginWorkerInfo is the server-declared runtime state of one plugin's
// Integration Worker plus its grant-approval state, surfaced in the Plugin
// Surface status (ADR-0070 status card). It carries no secret material.
type PluginWorkerInfo struct {
	PluginID             string                     `json:"pluginID"`
	Version              string                     `json:"version,omitempty"`
	ArtifactSHA256       string                     `json:"artifactSHA256,omitempty"`
	State                string                     `json:"state"`
	LastError            string                     `json:"lastError,omitempty"`
	Installed            bool                       `json:"installed"`
	Grants               []PluginGrantInfo          `json:"grants"`
	OutboundOrigins      []PluginOutboundOriginInfo `json:"outboundOrigins"`
	LocalOutboundOrigins []string                   `json:"localOutboundOrigins"`
	UpdateSource         *PluginUpdateSourceInfo    `json:"updateSource,omitempty"`
	// LifecycleActions is the closed set of server-owned actions a Manager/Console
	// may request for this plugin. Stable ids; the client renders
	// native controls.
	LifecycleActions []string `json:"lifecycleActions"`
}

// PluginGrantInfo is one permission grant's approval + Reveal-scope binding
// state. HighRisk and Approved drive the re-approval UI; the bound Profile / all-
// Libraries flags drive the read-scope display.
type PluginGrantInfo struct {
	Kind           string `json:"kind"`
	HighRisk       bool   `json:"highRisk"`
	Approved       bool   `json:"approved"`
	BoundProfileID string `json:"boundProfileID,omitempty"`
	AllLibraries   bool   `json:"allLibraries"`
}

// PluginUpdateSourceInfo is the operator-configured Update Source (ADR-0058 — not
// a marketplace). The pin material is surfaced so an operator can confirm what
// is trusted; it carries no secret.
type PluginUpdateSourceInfo struct {
	Kind     string `json:"kind"`
	Location string `json:"location"`
	PinKind  string `json:"pinKind"`
	Pin      string `json:"pin"`
}

// pluginWorkerInfo assembles the server-declared worker surface for one plugin.
// A plugin with no installed worker still returns its grant/lifecycle shape so
// the Console can render "not installed" with the configurable actions.
func (h *Handler) pluginWorkerInfo(ctx context.Context, pluginID string) (PluginWorkerInfo, error) {
	info := PluginWorkerInfo{
		PluginID:             pluginID,
		State:                "not-installed",
		Grants:               []PluginGrantInfo{},
		OutboundOrigins:      []PluginOutboundOriginInfo{},
		LocalOutboundOrigins: []string{},
		LifecycleActions:     advertisedPluginLifecycleActions(),
	}
	worker, installed, err := h.store.IntegrationWorker(ctx, pluginID)
	if err != nil {
		return PluginWorkerInfo{}, err
	}
	if installed {
		info.Installed = true
		info.Version = worker.Version
		info.ArtifactSHA256 = worker.ArtifactSHA256
		info.State = worker.State
		info.LastError = worker.LastError
	}
	grants, err := h.store.PluginGrants(ctx, pluginID)
	if err != nil {
		return PluginWorkerInfo{}, err
	}
	_, manifestBinding, manifestErr := h.verifiedWorkerManifest(ctx, pluginID)
	for _, g := range grants {
		approved := g.Approved
		if approved && integrationhost.IsHighRisk(g.Kind) {
			binding, ok, bindingErr := integrationhost.GrantApprovalBinding(h.store.IntegrationArtifactRoot(), pluginID, g.Kind)
			approved = manifestErr == nil && bindingErr == nil && ok && binding == manifestBinding && manifestBinding != ""
		}
		info.Grants = append(info.Grants, PluginGrantInfo{
			Kind:           g.Kind,
			HighRisk:       integrationhost.IsHighRisk(g.Kind),
			Approved:       approved,
			BoundProfileID: string(g.BoundProfileID),
			AllLibraries:   g.AllLibraries,
		})
	}
	if outboundCtrl, ok := h.integrationLifecycle.(integrationOutboundController); ok {
		policy, hasPolicy, policyErr := outboundCtrl.OutboundPolicy(ctx, pluginID)
		if policyErr != nil {
			return PluginWorkerInfo{}, policyErr
		}
		if hasPolicy {
			approvedSet := make(map[string]bool, len(policy.Approved))
			for _, origin := range policy.Approved {
				approvedSet[origin] = true
			}
			for _, origin := range policy.Declared {
				info.OutboundOrigins = append(info.OutboundOrigins, PluginOutboundOriginInfo{
					Origin:   origin,
					Approved: approvedSet[origin],
				})
			}
			if len(policy.LocalApproved) > 0 {
				info.LocalOutboundOrigins = append([]string(nil), policy.LocalApproved...)
			}
		}
	}
	src, hasSrc, err := h.store.PluginUpdateSource(ctx, pluginID)
	if err != nil {
		return PluginWorkerInfo{}, err
	}
	if hasSrc {
		info.UpdateSource = &PluginUpdateSourceInfo{
			Kind: src.Kind, Location: src.Location, PinKind: src.PinKind, Pin: src.Pin,
		}
	}
	return info, nil
}

// pluginWorkerField is the read resolver: the server-declared worker surface for
// one plugin named by the pluginID variable. Manager-gated in execute().
func (h *Handler) pluginWorkerField(ctx context.Context, req request) (PluginWorkerInfo, error) {
	pluginID := trimmedVariable(req, "pluginID")
	if pluginID == "" {
		return PluginWorkerInfo{}, clientError("pluginID is required")
	}
	if !h.knownWorkerPlugin(ctx, pluginID) {
		return PluginWorkerInfo{}, clientError("unknown plugin")
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

// approvePluginPermission approves (or revokes) a permission grant and records
// its Reveal-scope binding. High-risk grants are inert until approved here — the
// human gate ADR-0058 requires. Mutually-exclusive scope flags are rejected by
// the store (ErrGrantScopeConflict) and the DB CHECK. Manager-gated; audited.
func (h *Handler) approvePluginPermission(ctx context.Context, scope auth.Scope, req request) (PluginWorkerInfo, error) {
	pluginID := trimmedVariable(req, "pluginID")
	kind := trimmedVariable(req, "kind")
	if pluginID == "" || kind == "" {
		return PluginWorkerInfo{}, clientError("pluginID and kind are required")
	}
	if !h.knownWorkerPlugin(ctx, pluginID) {
		return PluginWorkerInfo{}, clientError("unknown plugin")
	}
	if !integrationhost.IsKnownPermission(kind) {
		return PluginWorkerInfo{}, clientError("unknown permission")
	}
	manifest, manifestBinding, err := h.verifiedWorkerManifest(ctx, pluginID)
	if err != nil {
		return PluginWorkerInfo{}, clientError("verified active plugin manifest is unavailable")
	}
	declared := false
	for _, permission := range manifest.Permissions {
		if permission.Kind == kind {
			declared = true
			break
		}
	}
	if !declared {
		return PluginWorkerInfo{}, clientError("permission is not declared by the active plugin manifest")
	}
	v := newVars(req)
	approved, _ := v.Bool("approved")
	allLibraries, _ := v.Bool("allLibraries")
	if err := v.Err(); err != nil {
		return PluginWorkerInfo{}, err
	}
	boundProfile := trimmedVariable(req, "boundProfileID")
	if boundProfile != "" && allLibraries {
		return PluginWorkerInfo{}, clientError("a grant cannot bind both a Profile and all Libraries")
	}
	grant := store.PluginGrantRow{
		PluginID:       pluginID,
		Kind:           kind,
		Approved:       approved,
		BoundProfileID: store.ProfileID(boundProfile),
		AllLibraries:   allLibraries,
	}
	if err := h.appendIntegrationActivity(ctx, scope, store.ActivityPluginGrant, pluginID); err != nil {
		return PluginWorkerInfo{}, err
	}
	if integrationhost.IsHighRisk(kind) {
		// Clear any stale marker before changing the row. A failed approval
		// write can therefore never reactivate an earlier binding.
		if err := integrationhost.SetGrantApprovalBinding(h.store.IntegrationArtifactRoot(), pluginID, kind, ""); err != nil {
			return PluginWorkerInfo{}, err
		}
	}
	if err := h.store.SetPluginGrant(ctx, grant, time.Now().UTC()); err != nil {
		return PluginWorkerInfo{}, err
	}
	if integrationhost.IsHighRisk(kind) && approved {
		if err := integrationhost.SetGrantApprovalBinding(h.store.IntegrationArtifactRoot(), pluginID, kind, manifestBinding); err != nil {
			return PluginWorkerInfo{}, err
		}
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

// setPluginOutboundOrigin approves or revokes one manifest-declared outbound
// origin for an Integration Worker. Manager-gated; audited by Lifecycle.
func (h *Handler) setPluginOutboundOrigin(ctx context.Context, _ auth.Scope, req request) (PluginWorkerInfo, error) {
	pluginID := trimmedVariable(req, "pluginID")
	origin := trimmedVariable(req, "origin")
	if pluginID == "" || origin == "" {
		return PluginWorkerInfo{}, clientError("pluginID and origin are required")
	}
	if !h.knownWorkerPlugin(ctx, pluginID) {
		return PluginWorkerInfo{}, clientError("unknown plugin")
	}
	v := newVars(req)
	approved, hasApproved := v.Bool("approved")
	if err := v.Err(); err != nil {
		return PluginWorkerInfo{}, err
	}
	if !hasApproved {
		return PluginWorkerInfo{}, clientError("approved is required")
	}
	ctrl, ok := h.integrationLifecycle.(integrationOutboundController)
	if !ok {
		return PluginWorkerInfo{}, clientError("outbound origin policy is unavailable on this server")
	}
	var err error
	if approved {
		err = ctrl.ApproveOutboundOrigin(ctx, pluginID, origin)
	} else {
		err = ctrl.RevokeOutboundOrigin(ctx, pluginID, origin)
	}
	if err != nil {
		return PluginWorkerInfo{}, err
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

// setPluginLocalOutboundOrigin approves or revokes one operator-configured
// local/LAN origin for an Integration Worker. Manager-gated; audited by Lifecycle.
func (h *Handler) setPluginLocalOutboundOrigin(ctx context.Context, _ auth.Scope, req request) (PluginWorkerInfo, error) {
	pluginID := trimmedVariable(req, "pluginID")
	origin := trimmedVariable(req, "origin")
	if pluginID == "" || origin == "" {
		return PluginWorkerInfo{}, clientError("pluginID and origin are required")
	}
	if !h.knownWorkerPlugin(ctx, pluginID) {
		return PluginWorkerInfo{}, clientError("unknown plugin")
	}
	v := newVars(req)
	approved, hasApproved := v.Bool("approved")
	if err := v.Err(); err != nil {
		return PluginWorkerInfo{}, err
	}
	if !hasApproved {
		return PluginWorkerInfo{}, clientError("approved is required")
	}
	ctrl, ok := h.integrationLifecycle.(integrationLocalOutboundController)
	if !ok {
		return PluginWorkerInfo{}, clientError("local outbound origin policy is unavailable on this server")
	}
	var err error
	if approved {
		err = ctrl.ApproveLocalOutboundOrigin(ctx, pluginID, origin)
	} else {
		err = ctrl.RevokeLocalOutboundOrigin(ctx, pluginID, origin)
	}
	if err != nil {
		return PluginWorkerInfo{}, clientError(err.Error())
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

// setPluginUpdateSource configures the per-plugin Update Source. The
// kind/pin vocabularies are validated; this is an acquisition-adjacent surface
// pruned on App Store binaries by the existing ADR-0050 firewall (the descriptor
// read path runs server-side). Manager-gated; audited.
func (h *Handler) setPluginUpdateSource(ctx context.Context, scope auth.Scope, req request) (PluginWorkerInfo, error) {
	pluginID := trimmedVariable(req, "pluginID")
	if pluginID == "" {
		return PluginWorkerInfo{}, clientError("pluginID is required")
	}
	if !h.canConfigureWorkerPlugin(pluginID) {
		return PluginWorkerInfo{}, clientError("unknown plugin")
	}
	kind := trimmedVariable(req, "kind")
	if kind != "url" && kind != "folder" {
		return PluginWorkerInfo{}, clientError("kind must be url or folder")
	}
	pinKind := trimmedVariable(req, "pinKind")
	if pinKind != integrationhost.PinHash && pinKind != integrationhost.PinSigningKey {
		return PluginWorkerInfo{}, clientError("pinKind must be hash or signing-key")
	}
	location := trimmedVariable(req, "location")
	pin := trimmedVariable(req, "pin")
	if location == "" || pin == "" {
		return PluginWorkerInfo{}, clientError("location and pin are required")
	}
	// A signing-key pin must carry the trusted Ed25519 public key + detached
	// signature (both hex-encoded public trust material) so the launch path can
	// verify the artifact before it is launchable. Reject an incomplete config
	// here rather than failing closed only at launch.
	signingKey := trimmedVariable(req, "signingKey")
	signature := trimmedVariable(req, "signature")
	if pinKind == integrationhost.PinSigningKey && (signingKey == "" || signature == "") {
		return PluginWorkerInfo{}, clientError("signingKey and signature are required for signing-key pins")
	}
	src := store.PluginUpdateSourceRow{
		PluginID: pluginID, Kind: kind, Location: location, PinKind: pinKind, Pin: pin,
		SigningKey: signingKey, Signature: signature,
	}
	if err := h.appendIntegrationActivity(ctx, scope, store.ActivityPluginUpdate, pluginID); err != nil {
		return PluginWorkerInfo{}, err
	}
	if err := h.store.SetPluginUpdateSource(ctx, src, time.Now().UTC()); err != nil {
		return PluginWorkerInfo{}, err
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

// runPluginLifecycleAction requests one server-owned lifecycle action. The
// server performs the change and writes status/audit (ADR-0058: the Manager
// requests, the server acts). An action outside the closed vocabulary is
// rejected — Managers cannot invent server actions. Manager-gated; audited.
func (h *Handler) runPluginLifecycleAction(ctx context.Context, scope auth.Scope, req request) (PluginWorkerInfo, error) {
	pluginID := trimmedVariable(req, "pluginID")
	action := trimmedVariable(req, "action")
	if pluginID == "" || action == "" {
		return PluginWorkerInfo{}, clientError("pluginID and action are required")
	}
	if !h.knownWorkerPlugin(ctx, pluginID) {
		return PluginWorkerInfo{}, clientError("unknown plugin")
	}
	actionHandler, ok := pluginLifecycleActionHandlers()[action]
	if !ok {
		return PluginWorkerInfo{}, clientError("unknown lifecycle action")
	}
	return actionHandler(h, ctx, scope, req, pluginID)
}

func pluginLifecycleRunAction(h *Handler, ctx context.Context, scope auth.Scope, req request, pluginID string) (PluginWorkerInfo, error) {
	actionID := trimmedVariable(req, "actionID")
	if actionID == "" {
		actionID = trimmedVariable(req, "descriptorID")
	}
	if actionID == "" {
		return PluginWorkerInfo{}, clientError("actionID is required")
	}
	if h.integrationActionRunner == nil {
		return PluginWorkerInfo{}, clientError("plugin actions are unavailable on this server")
	}
	rawInputs := anyMapVar(req, "inputs")
	if err := h.runPluginDescriptorAction(ctx, scope, pluginID, actionID, rawInputs); err != nil {
		return PluginWorkerInfo{}, err
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

func pluginLifecycleDisable(h *Handler, ctx context.Context, scope auth.Scope, _ request, pluginID string) (PluginWorkerInfo, error) {
	worker, _, err := h.store.IntegrationWorker(ctx, pluginID)
	if err != nil {
		return PluginWorkerInfo{}, err
	}
	worker.PluginID = pluginID
	worker.State = "disabled"
	if err := h.store.SetIntegrationWorker(ctx, worker, time.Now().UTC()); err != nil {
		return PluginWorkerInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginUpdate, "plugin", pluginID, ""); err != nil {
		return PluginWorkerInfo{}, err
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

func pluginLifecycleCheckUpdate(h *Handler, ctx context.Context, scope auth.Scope, _ request, pluginID string) (PluginWorkerInfo, error) {
	ctrl, ok := h.integrationLifecycle.(integrationUpdateController)
	if !ok {
		return PluginWorkerInfo{}, clientError("plugin updates are unavailable on this server")
	}
	if _, err := ctrl.CheckUpdate(ctx, pluginID); err != nil {
		return PluginWorkerInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginUpdate, "plugin", pluginID, ""); err != nil {
		return PluginWorkerInfo{}, err
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

func pluginLifecycleStageUpdate(h *Handler, ctx context.Context, _ auth.Scope, _ request, pluginID string) (PluginWorkerInfo, error) {
	ctrl, ok := h.integrationLifecycle.(integrationUpdateController)
	if !ok {
		return PluginWorkerInfo{}, clientError("plugin updates are unavailable on this server")
	}
	if _, err := ctrl.StageUpdate(ctx, pluginID); err != nil {
		return PluginWorkerInfo{}, err
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

func pluginLifecycleApplyUpdate(h *Handler, ctx context.Context, _ auth.Scope, _ request, pluginID string) (PluginWorkerInfo, error) {
	if h.integrationLifecycle == nil {
		return PluginWorkerInfo{}, clientError("plugin updates are unavailable on this server")
	}
	if err := h.integrationLifecycle.ApplyUpdate(ctx, pluginID); err != nil {
		return PluginWorkerInfo{}, err
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

func pluginLifecycleRestartWorker(h *Handler, ctx context.Context, scope auth.Scope, _ request, pluginID string) (PluginWorkerInfo, error) {
	worker, installed, err := h.store.IntegrationWorker(ctx, pluginID)
	if err != nil {
		return PluginWorkerInfo{}, err
	}
	if !installed {
		return PluginWorkerInfo{}, clientError("worker is not installed on this server")
	}
	if h.integrationActionRunner == nil {
		return PluginWorkerInfo{}, clientError("worker supervisor is unavailable on this server")
	}
	if restarter, ok := h.integrationActionRunner.(integrationWorkerRestarter); ok {
		if err := restarter.RestartWorker(ctx, pluginID); err != nil {
			return PluginWorkerInfo{}, err
		}
	} else {
		worker.State = "installed"
		worker.LastError = ""
		if err := h.store.SetIntegrationWorker(ctx, worker, time.Now().UTC()); err != nil {
			return PluginWorkerInfo{}, err
		}
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginUpdate, "plugin", pluginID, ""); err != nil {
		return PluginWorkerInfo{}, err
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

func pluginLifecycleTestConnection(h *Handler, ctx context.Context, scope auth.Scope, _ request, pluginID string) (PluginWorkerInfo, error) {
	manifest, _, err := h.verifiedWorkerManifest(ctx, pluginID)
	if err != nil {
		return PluginWorkerInfo{}, clientError("verified active plugin manifest is unavailable")
	}
	hasTestAction := false
	for _, action := range manifest.Actions {
		if action.ID == integrationhost.ActionTestConnection {
			hasTestAction = true
			break
		}
	}
	if hasTestAction {
		if h.integrationActionRunner == nil {
			return PluginWorkerInfo{}, clientError("plugin actions are unavailable on this server")
		}
		if err := h.runPluginDescriptorAction(ctx, scope, pluginID, integrationhost.ActionTestConnection, nil); err != nil {
			return PluginWorkerInfo{}, err
		}
		return h.pluginWorkerInfo(ctx, pluginID)
	}
	if _, _, err := h.store.PluginUpdateSource(ctx, pluginID); err != nil {
		return PluginWorkerInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginUpdate, "plugin", pluginID, ""); err != nil {
		return PluginWorkerInfo{}, err
	}
	return h.pluginWorkerInfo(ctx, pluginID)
}

func (h *Handler) appendIntegrationActivity(ctx context.Context, scope auth.Scope, action, pluginID string) error {
	return h.store.AppendActivity(ctx, store.ActivityEntry{
		OccurredAt: time.Now().UTC(),
		Action:     action,
		SessionID:  scope.SessionID,
		DeviceID:   scope.DeviceID,
		ProfileID:  scope.ProfileID,
		TargetType: "plugin",
		TargetID:   pluginID,
		TokenID:    scope.APITokenID,
		APIKeyID:   scope.APIKeyID,
	})
}

const actionPluginRunAction = "plugin.run_action"

type wasmActionCapabilityChecker interface {
	HasWASMActionProvider(pluginID string) bool
}

func (h *Handler) runPluginDescriptorAction(ctx context.Context, scope auth.Scope, pluginID, actionID string, rawInputs map[string]any) error {
	var (
		actions         []plugin.ActionSpec
		manifestBinding string
		isWorker        bool
	)
	manifest, binding, err := h.verifiedWorkerManifest(ctx, pluginID)
	if err == nil {
		actions = manifest.Actions
		manifestBinding = binding
		isWorker = true
	} else {
		wasmChecker, hasChecker := h.integrationActionRunner.(wasmActionCapabilityChecker)
		if !hasChecker || !wasmChecker.HasWASMActionProvider(pluginID) {
			return clientError("verified active plugin manifest is unavailable")
		}
		if _, incompat := h.incompatiblePlugin(plugin.ID(pluginID)); incompat || h.plugins == nil || h.pluginSuppressed(plugin.ID(pluginID)) {
			return clientError("verified active plugin manifest is unavailable")
		}
		if _, active := h.plugins.Bundle(plugin.ID(pluginID)); !active {
			return clientError("verified active plugin manifest is unavailable")
		}
		bundle, ok := h.consoleManagedBundle(plugin.ID(pluginID))
		if !ok {
			return clientError("verified active plugin manifest is unavailable")
		}
		actions = bundle.Actions
	}
	var spec plugin.ActionSpec
	for _, action := range actions {
		if action.ID == actionID {
			spec = action
			break
		}
	}
	if spec.ID == "" {
		return clientError("unknown plugin action")
	}
	encodedInputs, err := encodeActionInputs(spec, rawInputs)
	if err != nil {
		return err
	}
	grants, err := h.store.PluginGrants(ctx, pluginID)
	if err != nil {
		return err
	}
	approved := map[string]bool{}
	for _, grant := range grants {
		if !grant.Approved {
			continue
		}
		if isWorker && integrationhost.IsHighRisk(grant.Kind) {
			binding, ok, bindingErr := integrationhost.GrantApprovalBinding(h.store.IntegrationArtifactRoot(), pluginID, grant.Kind)
			if bindingErr != nil || !ok || binding != manifestBinding {
				continue
			}
		}
		approved[grant.Kind] = true
	}
	for _, kind := range spec.RequiredPermissions {
		if !integrationhost.IsKnownPermission(kind) {
			return clientError("unknown permission")
		}
		if !approved[kind] {
			return clientError(fmt.Sprintf("permission %s is not approved", kind))
		}
	}
	if scope.ProfileID != "" {
		ctx = wasmrt.WithProfileID(ctx, string(scope.ProfileID))
	}
	if len(encodedInputs) > 0 {
		if ir, ok := h.integrationActionRunner.(integrationhost.ActionInputRunner); ok {
			if err := ir.RunActionWithInputs(ctx, pluginID, actionID, encodedInputs); err != nil {
				return err
			}
		} else if err := h.integrationActionRunner.RunAction(ctx, pluginID, actionID); err != nil {
			return err
		}
	} else if err := h.integrationActionRunner.RunAction(ctx, pluginID, actionID); err != nil {
		return err
	}
	return h.logActivity(ctx, scope, actionPluginRunAction, "plugin", pluginID, "")
}

func encodeActionInputs(spec plugin.ActionSpec, rawInputs map[string]any) (map[string]string, error) {
	if len(rawInputs) == 0 && len(spec.InputFields) == 0 {
		return nil, nil
	}
	fieldByName := make(map[string]plugin.ConfigFieldSpec, len(spec.InputFields))
	for _, f := range spec.InputFields {
		fieldByName[f.Name] = f
	}
	encoded := make(map[string]string, len(rawInputs))
	for name, raw := range rawInputs {
		field, ok := fieldByName[name]
		if !ok {
			return nil, clientError("unknown action input field " + name)
		}
		val, err := encodePluginConfigValue(field, raw)
		if err != nil {
			return nil, err
		}
		if err := plugin.ValidateConfigFieldValue(field, val); err != nil {
			return nil, clientError(err.Error())
		}
		encoded[name] = val
	}
	for _, f := range spec.InputFields {
		if val, provided := encoded[f.Name]; !provided || strings.TrimSpace(val) == "" {
			if f.Default != "" {
				if err := plugin.ValidateConfigFieldValue(f, f.Default); err != nil {
					return nil, clientError(err.Error())
				}
				encoded[f.Name] = f.Default
			} else if f.Required {
				return nil, clientError(f.Name + " is required")
			}
		}
	}
	if len(encoded) == 0 {
		return nil, nil
	}
	return encoded, nil
}

func (h *Handler) verifiedWorkerManifest(ctx context.Context, pluginID string) (plugin.PackageManifest, string, error) {
	worker, ok, err := h.store.IntegrationWorker(ctx, pluginID)
	if err != nil {
		return plugin.PackageManifest{}, "", err
	}
	if !ok || worker.ArtifactSHA256 == "" {
		return plugin.PackageManifest{}, "", errors.New("verified worker artifact is unavailable")
	}
	artifact := integrationhost.Artifact{
		PluginID:       pluginID,
		Path:           filepath.Join(h.store.IntegrationArtifactRoot(), "sha256", worker.ArtifactSHA256),
		VerifiedSHA256: worker.ArtifactSHA256,
	}
	if err := artifact.Verify(integrationhost.Pin{Kind: integrationhost.PinHash, Hash: worker.ArtifactSHA256}); err != nil {
		return plugin.PackageManifest{}, "", err
	}
	raw, err := integrationhost.ReadPackageManifest(integrationhost.VerifiedUpdateManifestPath(artifact.Path))
	if errors.Is(err, os.ErrNotExist) {
		return plugin.PackageManifest{}, "", errors.New("verified worker manifest is unavailable")
	}
	if err != nil {
		return plugin.PackageManifest{}, "", err
	}
	manifest, err := plugin.ParsePackageManifest(raw)
	if err != nil {
		return plugin.PackageManifest{}, "", err
	}
	if manifest.ID != pluginID || manifest.Tier != plugin.TierIntegration {
		return plugin.PackageManifest{}, "", errors.New("verified worker manifest identity is invalid")
	}
	binding, err := integrationhost.ManifestApprovalBinding(worker.ArtifactSHA256, raw)
	return manifest, binding, err
}

// knownPlugin reports whether the registry loaded a plugin with this id — the
// same membership guard setPluginActive uses, so a phantom plugin can never get
// a worker/grant/update-source row.
func (h *Handler) knownPlugin(pluginID string) bool {
	if h.plugins == nil {
		return false
	}
	if h.pluginSuppressed(plugin.ID(pluginID)) {
		return false
	}
	_, found := h.plugins.Bundle(plugin.ID(pluginID))
	return found
}

// canConfigureWorkerPlugin permits configuring an Update Source for either a
// loaded plugin or any valid, unsuppressed plugin slug (decoupled standalone
// Integration Workers before first install).
func (h *Handler) canConfigureWorkerPlugin(pluginID string) bool {
	if !plugin.ValidID(pluginID) || h.pluginSuppressed(plugin.ID(pluginID)) {
		return false
	}
	return true
}

// knownWorkerPlugin permits Integration Worker inspection and lifecycle ops for
// any loaded plugin OR any valid, unsuppressed plugin ID that already has an
// installed worker or configured Update Source row.
func (h *Handler) knownWorkerPlugin(ctx context.Context, pluginID string) bool {
	if h.knownPlugin(pluginID) {
		return true
	}
	if !h.canConfigureWorkerPlugin(pluginID) || h.store == nil {
		return false
	}
	if _, ok, err := h.store.IntegrationWorker(ctx, pluginID); err == nil && ok {
		return true
	}
	if _, ok, err := h.store.PluginUpdateSource(ctx, pluginID); err == nil && ok {
		return true
	}
	return false
}
