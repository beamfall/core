package app

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// integrationExtensionWiring is the extension broker state one server's
// workers share. Startup wiring covers the workers built at boot; a worker held
// at boot or relaunched from an updated artifact rewires itself here so its
// broker seams follow the manifest of the generation that actually launches.
type integrationExtensionWiring struct {
	mu      sync.Mutex
	st      *store.Store
	broker  *integrationhost.LocalExtensionBroker
	workers map[string]*integrationManager
	// awaitingParent holds, by parent plugin ID, the children quarantined at
	// boot only because that parent was held. The parent's first launch
	// re-admits them.
	awaitingParent map[string][]heldExtensionChild
}

// heldExtensionChild is a child quarantined at boot for a held parent: the
// state its row had before quarantine and the exact cause recorded, so
// re-admission skips a child that was since quarantined for another reason.
type heldExtensionChild struct {
	child      *integrationManager
	priorState string
	cause      string
}

// ensureBroker returns the shared broker, creating it on first use. Startup
// holds no lock (it runs before supervision); rewires call it under w.mu.
func (w *integrationExtensionWiring) ensureBroker() *integrationhost.LocalExtensionBroker {
	if w.broker == nil {
		w.broker = integrationhost.NewLocalExtensionBroker()
	}
	return w.broker
}

// integrationManifestSnapshot is a worker's launch manifest read under its lock.
type integrationManifestSnapshot struct {
	manifest        plugin.PackageManifest
	hasManifest     bool
	permissions     []string
	manifestBinding string
}

func (m *integrationManager) manifestSnapshot() integrationManifestSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return integrationManifestSnapshot{
		manifest:        m.manifest,
		hasManifest:     m.hasManifest,
		permissions:     m.permissions,
		manifestBinding: m.manifestBinding,
	}
}

// rewireExtensions wires m's current manifest into the shared broker, the same
// validation and grant attenuation the startup path applies: a declared
// extension point gives m the broker seam, and each declared extension
// registers a binding against its parent's live manifest. A worker whose
// manifest no longer declares either loses the corresponding seam. A failure
// quarantines the worker before it launches. Bindings a previous generation
// registered are removed first, so a manifest that drops an extension leaves
// no stale binding behind.
func (m *integrationManager) rewireExtensions() error {
	w := m.extensions
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.broker != nil {
		w.broker.RemoveBindings(m.pluginID)
	}
	self := m.manifestSnapshot()

	m.mu.Lock()
	if self.hasManifest && len(self.manifest.ExtensionPoints) > 0 {
		m.deps.Extensions = w.ensureBroker()
	} else {
		m.deps.Extensions = nil
	}
	m.mu.Unlock()

	if !self.hasManifest || len(self.manifest.Extends) == 0 {
		m.mu.Lock()
		m.extensionBroker = nil
		m.attenuatedGrant = nil
		m.mu.Unlock()
		return nil
	}

	peers := make(map[string]integrationManifestSnapshot, len(w.workers))
	for id, peer := range w.workers {
		if peer == nil || peer == m {
			continue
		}
		if snap := peer.manifestSnapshot(); snap.hasManifest {
			peers[id] = snap
		}
	}
	checkSet := make([]plugin.PackageManifest, 0, len(peers)+1)
	for _, peer := range peers {
		checkSet = append(checkSet, peer.manifest)
	}
	checkSet = append(checkSet, self.manifest)
	if err := plugin.ValidatePackageExtensions(checkSet); err != nil {
		return quarantineIntegrationWorkerError(err)
	}

	broker := w.ensureBroker()
	var childSource integrationhost.ManifestGrantSource = integrationGrantStore{
		st:                  w.st,
		declaredPermissions: self.permissions,
		manifestBinding:     self.manifestBinding,
	}
	for _, ext := range self.manifest.Extends {
		parent, ok := peers[ext.ParentPluginID]
		var slot plugin.ExtensionPointSpec
		found := false
		if ok {
			for _, candidate := range parent.manifest.ExtensionPoints {
				if candidate.ID == ext.ExtensionPointID {
					slot, found = candidate, true
					break
				}
			}
		}
		if !found {
			return quarantineIntegrationWorkerError(fmt.Errorf("integrationhost: missing parent %q extension point %q", ext.ParentPluginID, ext.ExtensionPointID))
		}
		binding := integrationhost.ExtensionBinding{
			ParentPluginID:       ext.ParentPluginID,
			ExtensionPointID:     ext.ExtensionPointID,
			ChildPluginID:        m.pluginID,
			Interface:            ext.Interface,
			InterfaceVersion:     ext.InterfaceVersion,
			PermissionCeiling:    slot.PermissionCeiling,
			RequestedPermissions: ext.RequestedPermissions,
			MaxPayloadBytes:      slot.MaxPayloadBytes,
			CallTimeoutSeconds:   slot.CallTimeoutSeconds,
			MaxConcurrentCalls:   slot.MaxConcurrentCalls,
			ResourceCeiling:      slot.ResourceCeiling,
			RequiredResources:    ext.RequiredResources,
		}
		if err := broker.RegisterBinding(binding); err != nil {
			return quarantineIntegrationWorkerError(err)
		}
		childSource = integrationhost.AttenuatedGrantSource{
			Parent: integrationGrantStore{
				st:                  w.st,
				declaredPermissions: parent.permissions,
				manifestBinding:     parent.manifestBinding,
			},
			Child:          childSource,
			Profiles:       w.st,
			ParentPluginID: ext.ParentPluginID,
			ChildPluginID:  m.pluginID,
			Binding:        binding,
		}
	}
	m.mu.Lock()
	m.extensionBroker = broker
	m.attenuatedGrant = childSource
	m.mu.Unlock()
	return nil
}

// dropExtensionBindings removes m's bindings from the shared broker when its
// generation retires; the next launch rewires them from its manifest.
func (m *integrationManager) dropExtensionBindings() {
	w := m.extensions
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.broker != nil {
		w.broker.RemoveBindings(m.pluginID)
	}
}

// holdForParent keeps a child quarantined at boot for a held parent under
// supervision as a deferred worker, so the parent's first launch can re-admit
// it. Its boot build is reused when it launches.
func (w *integrationExtensionWiring) holdForParent(child *integrationManager, parentID, priorState string, cause error) {
	built := &integrationManager{
		artifact:        child.artifact,
		manifest:        child.manifest,
		hasManifest:     child.hasManifest,
		permissions:     child.permissions,
		manifestBinding: child.manifestBinding,
	}
	child.build = func(context.Context) (*integrationManager, error) { return built, nil }
	if w.awaitingParent == nil {
		w.awaitingParent = map[string][]heldExtensionChild{}
	}
	w.awaitingParent[parentID] = append(w.awaitingParent[parentID], heldExtensionChild{
		child: child, priorState: priorState, cause: cause.Error(),
	})
}

// readmitChildren runs on a parent's first launch: each child quarantined at
// boot only because this parent was held is wired against the parent's
// manifest and returned to its prior state, which lets its supervision launch
// it. A child whose row has since changed, or that fails wiring, stays out.
func (w *integrationExtensionWiring) readmitChildren(ctx context.Context, parentID string, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	w.mu.Lock()
	held := w.awaitingParent[parentID]
	delete(w.awaitingParent, parentID)
	w.mu.Unlock()
	for _, h := range held {
		row, ok, err := w.st.IntegrationWorker(ctx, h.child.pluginID)
		if err != nil {
			logger.Error("integration extension child re-admission failed", "plugin_id", h.child.pluginID, "error", err)
			continue
		}
		if !ok || row.State != "failed" || row.LastError != h.cause {
			continue
		}
		if err := h.child.rewireExtensions(); err != nil {
			if qErr := quarantineIntegrationWorker(ctx, w.st, h.child.pluginID, err); qErr != nil {
				logger.Error("integration extension child re-admission failed", "plugin_id", h.child.pluginID, "error", qErr)
			}
			logger.Error("integration extension quarantined", "plugin_id", h.child.pluginID, "error", err)
			continue
		}
		row.State = h.priorState
		row.LastError = ""
		if err := w.st.SetIntegrationWorker(ctx, row, time.Now().UTC()); err != nil {
			logger.Error("integration extension child re-admission failed", "plugin_id", h.child.pluginID, "error", err)
			continue
		}
		logger.Info("integration extension child re-admitted", "plugin_id", h.child.pluginID, "parent_plugin_id", parentID)
	}
}
