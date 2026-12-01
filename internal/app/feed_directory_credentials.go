package app

import (
	"errors"
	"io/fs"
)

// podcastIndexCredentialPairs names the Podcast Index key and secret as one
// pair: each ref maps to its partner.
var podcastIndexCredentialPairs = map[string]string{ // #nosec G101 -- secret-store ref names, not credentials.
	"podcast-index-key":    "podcast-index-secret",
	"podcast-index-secret": "podcast-index-key",
}

// feedDirectoryCredentials is the feed searcher's credential source
// (CORE-3005). An official build bundles a Beamfall Podcast Index key and
// secret; an operator key in the secure store overrides it. The two halves
// resolve as a pair: once the operator saved either one, only the operator's
// files count, so an operator key is never signed with the bundled secret. A
// source build bundles nothing and resolves no pair, so it sends no Podcast
// Index request.
type feedDirectoryCredentials struct {
	source bundledSecrets
	pairs  map[string]string
}

func newFeedDirectoryCredentials(source bundledSecrets) feedDirectoryCredentials {
	return feedDirectoryCredentials{source: source, pairs: podcastIndexCredentialPairs}
}

// Secret implements SecretSource.
func (c feedDirectoryCredentials) Secret(ref string) (string, error) {
	partner, paired := c.pairs[ref]
	if paired && (c.operatorSaved(ref) || c.operatorSaved(partner)) {
		return c.source.secretFiles.Secret(ref)
	}
	return c.source.Secret(ref)
}

// operatorSaved reports whether the operator's secure store holds ref. An
// unreadable or over-permissive file counts as saved, so a broken operator
// secret is never masked by the bundled pair.
func (c feedDirectoryCredentials) operatorSaved(ref string) bool {
	_, err := c.source.secretFiles.Secret(ref)
	return !errors.Is(err, fs.ErrNotExist)
}
