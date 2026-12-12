package app

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/beamfall/core/internal/plugin"
)

// secretSetter is a SecretSource that can also save a secret.
type secretSetter interface {
	SetSecret(ref, value string) error
}

// pluginSecrets is a plugin hook's view of the server credential store: each
// ref the hook names is scoped to its plugin, the same store entry the graph
// writes for that plugin's scraper or setup credential (CORE-4277). A hook
// therefore never reads another plugin's secret of the same name.
type pluginSecrets struct {
	pluginID plugin.ID
	source   SecretSource
}

// Secret implements SecretSource.
func (s pluginSecrets) Secret(ref string) (string, error) {
	scoped := plugin.ScopedCredentialRef(s.pluginID, ref)
	if scoped == "" {
		return "", fmt.Errorf("invalid plugin credential ref %q", ref)
	}
	return s.source.Secret(scoped)
}

// SetSecret saves ref for the plugin; an empty value clears it.
func (s pluginSecrets) SetSecret(ref, value string) error {
	writer, ok := s.source.(secretSetter)
	if !ok {
		return errors.New("plugin credential store is read-only")
	}
	scoped := plugin.ScopedCredentialRef(s.pluginID, ref)
	if scoped == "" {
		return fmt.Errorf("invalid plugin credential ref %q", ref)
	}
	return writer.SetSecret(scoped, value)
}

// migratePluginCredentialRefs moves secrets a plugin hook once kept under
// unscoped refs (the feed directory key pair, CORE-2962) to the plugin's scoped
// refs. A scoped secret already saved wins and the unscoped copy is removed;
// an unreadable unscoped secret is left alone and named in a warning. It
// logs refs and counts, never a value, and a rerun finds nothing to do.
func migratePluginCredentialRefs(files secretFiles, pluginID plugin.ID, refs []string, logger *slog.Logger) {
	moved, removed := 0, 0
	for _, ref := range refs {
		scoped := plugin.ScopedCredentialRef(pluginID, ref)
		if scoped == "" {
			continue
		}
		value, err := files.Secret(ref)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			logger.Warn("plugin credential left under its old ref: it is unreadable", "plugin", string(pluginID), "ref", ref)
			continue
		}
		_, scopedErr := files.Secret(scoped)
		switch {
		case scopedErr == nil:
			if err := files.SetSecret(ref, ""); err != nil {
				logger.Warn("plugin credential old ref could not be removed", "plugin", string(pluginID), "ref", ref)
				continue
			}
			removed++
		case errors.Is(scopedErr, fs.ErrNotExist):
			if err := files.MoveSecret(ref, scoped, value, value); err != nil {
				logger.Warn("plugin credential could not be moved to its plugin", "plugin", string(pluginID), "ref", ref)
				continue
			}
			moved++
		default:
			logger.Warn("plugin credential left under its old ref: the plugin's copy is unreadable", "plugin", string(pluginID), "ref", ref)
		}
	}
	if moved+removed > 0 {
		logger.Info("plugin credentials moved to their plugin", "plugin", string(pluginID), "moved", moved, "removed", removed)
	}
}
