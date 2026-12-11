package app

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

// Secret implements SecretSource.
func (c feedDirectoryCredentials) Secret(ref string) (string, error) {
	if _, podcastIndex := c.pairs[ref]; podcastIndex {
		return c.source.secretFiles.Secret(ref)
	}
	return c.source.Secret(ref)
}
