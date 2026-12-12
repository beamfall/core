package app

import "github.com/beamfall/core/internal/plugin"

// podcastIndexCredentialPairs names the Podcast Index key and secret refs.
var podcastIndexCredentialPairs = map[string]string{ // #nosec G101 -- secret-store ref names, not credentials.
	"podcast-index-key":    "podcast-index-secret",
	"podcast-index-secret": "podcast-index-key",
}

// feedDirectoryCredentials is the feed searcher's credential source.
// Podcast Index keys are per-operator only (owner decision 2026-12-11,
// CORE-4266): the Podcast Index ToS v1.1 4.2.1 bars developer credentials
// embedded in open source projects, so no build bundles one. The
// Podcast Index refs resolve from the operator's secure store alone and
// never from BundledCredentials; without an operator pair the searcher
// sends no Podcast Index request. Other refs keep the bundled fallback.
type feedDirectoryCredentials struct {
	source bundledSecrets
	pairs  map[string]string
}

func newFeedDirectoryCredentials(source bundledSecrets) feedDirectoryCredentials {
	return feedDirectoryCredentials{source: source, pairs: podcastIndexCredentialPairs}
}

// Secret implements SecretSource. The searcher hook reads its refs scoped to
// its plugin (CORE-4277), so a Podcast Index ref is recognised by the name
// the plugin declared, scoped or not, and never falls back to a bundled pair.
func (c feedDirectoryCredentials) Secret(ref string) (string, error) {
	if _, podcastIndex := c.pairs[declaredCredentialRef(ref)]; podcastIndex {
		return c.source.secretFiles.Secret(ref)
	}
	return c.source.Secret(ref)
}

// declaredCredentialRef is the ref a plugin declared, before the registry
// scoped it to the plugin; an unscoped ref is returned as is.
func declaredCredentialRef(ref string) string {
	if _, declared, err := plugin.ParseScopedCredentialRef(ref); err == nil {
		return declared
	}
	return ref
}
