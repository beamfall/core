package main

import (
	"testing"
	"time"
)

type writableDirectorySecrets map[string]string

func (s writableDirectorySecrets) Secret(ref string) (string, error) { return s[ref], nil }

func (s writableDirectorySecrets) SetSecret(ref, value string) error {
	if value == "" {
		delete(s, ref)
		return nil
	}
	s[ref] = value
	return nil
}

func TestFeedDirectorySearcherStoresAndClearsCredential(t *testing.T) {
	secrets := writableDirectorySecrets{}
	searcher := newFeedDirectorySearcher(nil, secrets, "https://directory.example", "", "", time.Now)
	searcher.cache["stale"] = cachedFeedSearch{}
	if searcher.DirectoryCredentialConfigured() {
		t.Fatal("empty store reported a configured credential")
	}
	if err := searcher.SetDirectoryCredential(" key-1 ", " secret-1 "); err != nil {
		t.Fatal(err)
	}
	if secrets[indexCredentialKeyRef] != "key-1" || secrets[indexCredentialSecretRef] != "secret-1" || !searcher.DirectoryCredentialConfigured() {
		t.Fatalf("stored credential = %v", secrets)
	}
	if len(searcher.cache) != 0 {
		t.Fatal("credential change kept cached search results")
	}
	if err := searcher.SetDirectoryCredential("", ""); err != nil {
		t.Fatal(err)
	}
	if len(secrets) != 0 || searcher.DirectoryCredentialConfigured() {
		t.Fatalf("clear left %v", secrets)
	}
}

func TestFeedDirectorySearcherRefusesReadOnlySecretStore(t *testing.T) {
	searcher := newFeedDirectorySearcher(nil, directoryTestSecrets{}, "https://directory.example", "", "", time.Now)
	if err := searcher.SetDirectoryCredential("k", "s"); err == nil {
		t.Fatal("read-only secret store accepted a credential")
	}
}
