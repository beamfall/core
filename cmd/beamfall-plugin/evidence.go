package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/plugin-sdk/catalogindex"
)

// Each input package has a matching directory under --evidence-dir.
// The reviewer supplies provenance.json and checks the stated source revision.
// Verify the exact bytes before signing any approval or artifact envelope.
func applyEvidence(entry *catalogindex.Entry, artifact []byte, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	raw, err := root.ReadFile("provenance.json")
	if err != nil {
		return err
	}
	var statement struct {
		Artifact   string                `json:"artifact_sha256"`
		Repository string                `json:"source_repository"`
		Commit     string                `json:"source_commit"`
		Source     string                `json:"source_sha256"`
		Notices    []catalogindex.Notice `json:"notices"`
	}
	if err := plugin.RejectDuplicateJSONKeys(raw); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &statement); err != nil {
		return err
	}
	provenance := fmt.Sprintf("%x", sha256.Sum256(raw))
	if statement.Artifact != entry.ArtifactSHA256 || len(statement.Notices) == 0 ||
		statement.Source == statement.Artifact || statement.Source == provenance ||
		strings.HasPrefix(statement.Artifact, statement.Commit) {
		return errors.New("missing notices, mismatched artifact or placeholder source digest")
	}
	source, err := root.ReadFile("source.tar")
	if err != nil {
		return err
	}
	if len(source) == 0 {
		return errors.New("empty source archive")
	}
	notices := make(map[string][]byte)
	for _, notice := range statement.Notices {
		data, err := root.ReadFile(notice.Path)
		if err != nil {
			return err
		}
		if len(data) == 0 || notice.Path == "source.tar" || notice.Path == "provenance.json" ||
			notice.SHA256 == statement.Artifact || notice.SHA256 == statement.Source || notice.SHA256 == provenance {
			return fmt.Errorf("empty or placeholder notice %q", notice.Path)
		}
		notices[notice.Path] = data
	}
	entry.Legal.SourceRepository = statement.Repository
	entry.Legal.SourceCommit = statement.Commit
	entry.Legal.SourceSHA256 = statement.Source
	entry.Legal.ProvenanceSHA256 = provenance
	entry.Legal.Notices = statement.Notices
	return catalogindex.VerifyEntryBytes(*entry, catalogindex.EntryBytes{Artifact: artifact, Source: source, Provenance: raw, Notices: notices})
}
