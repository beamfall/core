package app

import (
	"fmt"
	"sync"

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
// registered stay in the broker, which has no removal; the retired
// generation's invoker is already cleared, so calls to them fail closed.
func (m *integrationManager) rewireExtensions() error {
	w := m.extensions
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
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
