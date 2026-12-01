package main

import (
	"errors"
	"strings"

	"github.com/beamfall/core/internal/graph"
)

// The extended directory's operator-supplied credential (CORE-2962). Both
// halves live in the secure store under these refs; the graph only writes
// them and reports whether they are present.
const (
	indexCredentialKeyRef    = "podcast-index-key"    // #nosec G101 -- a secure-store ref or display name, not a credential.
	indexCredentialSecretRef = "podcast-index-secret" // #nosec G101 -- a secure-store ref or display name, not a credential.
	indexCredentialProvider  = "Podcast Index"        // #nosec G101 -- a secure-store ref or display name, not a credential.
)

var _ graph.FeedDirectoryCredentials = (*feedDirectorySearcher)(nil)

type secretWriter interface {
	SetSecret(ref, value string) error
}

func (s *feedDirectorySearcher) DirectoryCredentialProvider() string {
	return indexCredentialProvider
}

func (s *feedDirectorySearcher) DirectoryCredentialConfigured() bool {
	_, _, ok := s.indexCredentials()
	return ok
}

// SetDirectoryCredential stores key and secret, or clears both when both are
// empty, then drops cached results so the next search uses the new state.
func (s *feedDirectorySearcher) SetDirectoryCredential(key, secret string) error {
	writer, ok := s.secrets.(secretWriter)
	if !ok {
		return errors.New("feed directory credential store is read-only")
	}
	key, secret = strings.TrimSpace(key), strings.TrimSpace(secret)
	if err := writer.SetSecret(indexCredentialKeyRef, key); err != nil {
		return err
	}
	if err := writer.SetSecret(indexCredentialSecretRef, secret); err != nil {
		return err
	}
	s.mu.Lock()
	clear(s.cache)
	s.mu.Unlock()
	if s.trending != nil {
		s.trending.mu.Lock()
		clear(s.trending.cache)
		s.trending.mu.Unlock()
	}
	return nil
}
