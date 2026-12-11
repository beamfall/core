package app

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"

	scrobble "github.com/beamfall/plugin-sdk/scrobble"

	"github.com/beamfall/core/internal/plugin"
)

// scrobbleSetupAdapter is a scrobble adapter an active plugin's hook can build
// from the plugin's server setup credentials instead of scrobble-adapters.json
// (CORE-4278).
type scrobbleSetupAdapter struct {
	pluginID plugin.ID
	refs     scrobble.AdapterConfig
	factory  scrobble.AdapterFactory
}

// declaredSetupRefs lists the refs a hook names, in field order.
func declaredSetupRefs(refs scrobble.AdapterConfig) []string {
	var named []string
	for _, ref := range []string{refs.ClientIDRef, refs.APIKeyRef, refs.APISecretRef} {
		if ref != "" {
			named = append(named, ref)
		}
	}
	return named
}

// buildScrobbleSetupAdapters builds each setup adapter whose service
// scrobble-adapters.json does not list and whose refs are all saved in the
// plugin's server credentials. None saved leaves the adapter dormant; some
// saved, an unreadable secret or a factory error skips it with a warning that
// names the service and refs, never a value, so a half-entered pair cannot
// stop the server.
func buildScrobbleSetupAdapters(files secretFiles, client scrobble.Doer, listed map[scrobble.Service]bool, setup []scrobbleSetupAdapter, logger *slog.Logger) []scrobble.Adapter {
	var adapters []scrobble.Adapter
	for _, entry := range setup {
		service := entry.refs.Service
		refs := declaredSetupRefs(entry.refs)
		if listed[service] || len(refs) == 0 {
			continue
		}
		secrets := pluginSecrets{pluginID: entry.pluginID, source: files}
		var saved, missing []string
		unreadable := false
		for _, ref := range refs {
			_, err := secrets.Secret(ref)
			switch {
			case err == nil:
				saved = append(saved, ref)
			case errors.Is(err, fs.ErrNotExist):
				missing = append(missing, ref)
			default:
				unreadable = true
				logger.Warn("scrobble adapter not activated: a setup credential is unreadable", "service", string(service), "plugin", string(entry.pluginID), "ref", ref)
			}
		}
		if unreadable {
			continue
		}
		if len(saved) == 0 {
			continue // dormant: the operator has not entered the credentials
		}
		if len(missing) > 0 {
			logger.Warn("scrobble adapter not activated: setup credentials are incomplete", "service", string(service), "plugin", string(entry.pluginID), "missing", missing)
			continue
		}
		var adapter scrobble.Adapter
		guarded := scrobbleOriginDoer{next: client, endpoints: func() []string {
			if adapter == nil {
				return nil
			}
			return adapter.DeclaredEndpoints()
		}}
		built, err := entry.factory(guarded, entry.refs, secrets)
		if err != nil {
			logger.Warn("scrobble adapter not activated from setup credentials", "service", string(service), "plugin", string(entry.pluginID))
			continue
		}
		adapter = built
		adapters = append(adapters, built)
	}
	return adapters
}

// scrobbleOriginDoer limits a setup adapter's requests to the origins it
// declares, as scrobble.LoadAdapters does for the adapters it builds; the
// shared client already refuses origin-changing redirects.
type scrobbleOriginDoer struct {
	next      scrobble.Doer
	endpoints func() []string
}

func (d scrobbleOriginDoer) Do(req *http.Request) (*http.Response, error) {
	// RedirectGuard is the SDK's origin check; it reads only req.
	if err := scrobble.RedirectGuard(d.endpoints)(req, nil); err != nil {
		if req == nil || req.URL == nil {
			return nil, errors.New("scrobble: outbound request has no URL")
		}
		return nil, fmt.Errorf("scrobble: outbound origin %s://%s is not declared by adapter", req.URL.Scheme, req.URL.Host)
	}
	return d.next.Do(req)
}

// setupCredentialPairs is every server setup credential pair: the feed
// directory's Podcast Index key and secret, and each scrobble adapter's API
// key and secret, which are entered together (CORE-4278).
func setupCredentialPairs(hooks []ScrobbleAdapterHook) map[string]string {
	pairs := make(map[string]string, len(podcastIndexCredentialPairs))
	for ref, partner := range podcastIndexCredentialPairs {
		pairs[ref] = partner
	}
	for _, hook := range hooks {
		key, secret := hook.SetupRefs.APIKeyRef, hook.SetupRefs.APISecretRef
		if key != "" && secret != "" {
			pairs[key] = secret
			pairs[secret] = key
		}
	}
	return pairs
}

// scrobbleCredentialRefClaims is the scrobble setup refs each plugin's hooks
// read, for the plugin inventory's credential-ref-conflict check.
func scrobbleCredentialRefClaims(hooks []ScrobbleAdapterHook) map[plugin.ID][]string {
	claims := map[plugin.ID][]string{}
	for _, hook := range hooks {
		if hook.PluginID == "" {
			continue
		}
		id := plugin.ID(hook.PluginID)
		claims[id] = append(claims[id], declaredSetupRefs(hook.SetupRefs)...)
	}
	return claims
}

// ScrobbleCredentialRefOption makes the plugin inventory treat each hook's
// scrobble setup refs as its plugin's credential claims, so another plugin
// cannot declare one (credential-ref-conflict, CORE-4278).
func ScrobbleCredentialRefOption(hooks []ScrobbleAdapterHook) plugin.InventoryOption {
	return plugin.WithExecutableCredentialRefs(scrobbleCredentialRefClaims(hooks))
}
