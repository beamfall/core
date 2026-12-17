package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/plugin-sdk/catalogindex"
)

func TestRegistryPublicationEvidence(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "registry")
	src := filepath.Join(dir, "src")
	packed := filepath.Join(dir, "packed")
	artifact := filepath.Join(packed, "theme.bfp")
	evidence := filepath.Join(dir, "evidence", "theme.bfp")
	run := func(args ...string) {
		t.Helper()
		if _, _, err := execCLI(t, args...); err != nil {
			t.Fatal(err)
		}
	}
	run("keygen", "--out", key, "--kid", "registry")
	run("init", src, "--id", "community-theme", "--template", "declarative")
	run("pack", "--bundle", filepath.Join(src, "bundle.json"), "--manifest", filepath.Join(src, "manifest.json"), "--out", artifact)
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	read := func(path string) []byte {
		t.Helper()
		b, err := root.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(evidence, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	sum := func(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }
	commit := strings.Repeat("a", 40)
	statement := fmt.Sprintf(`{"source_repository":"https://example.org/theme","source_commit":"%s","artifact_sha256":"%s","source_sha256":"%s","notices":[{"path":"LICENSE","sha256":"%s"}]}`, commit, sum(string(read("packed/theme.bfp"))), sum("archive"), sum("license"))
	write("provenance.json", statement)
	write("source.tar", "archive")
	write("LICENSE", "license")
	args := []string{"repo", "build", "--dir", packed, "--base-url", "https://example.org", "--sign-key", key + ".key", "--key-id", "registry", "--allow-third-party", "--out"}
	out := filepath.Join(dir, "repo")
	run(append(args, out, "--evidence-dir", filepath.Dir(evidence))...)
	pub, err := loadPublicKey(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	index, err := catalogindex.ParseAndVerifyWithOptions(read("repo/catalog-index.v2.json"), map[string]ed25519.PublicKey{"registry": pub}, 0, catalogindex.VerifyOptions{AllowThirdParty: true})
	if err != nil {
		t.Fatal(err)
	}
	if index.SchemaVersion != 2 {
		t.Fatalf("catalog-index.v2.json has schema %d", index.SchemaVersion)
	}
	legal := index.Entries[0].Legal
	if legal.SourceCommit != commit || legal.SourceSHA256 != sum("archive") || legal.ProvenanceSHA256 != sum(statement) || legal.Notices[0].SHA256 != sum("license") {
		t.Fatal(legal)
	}
	reject := func(want string, flags ...string) {
		t.Helper()
		dst := t.TempDir()
		_, _, err := execCLI(t, append(append(args, dst), flags...)...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q, got %v", want, err)
		}
		if _, err := os.Stat(filepath.Join(dst, "catalog-index.v2.json")); !os.IsNotExist(err) {
			t.Fatal("unexpected catalog", err)
		}
	}
	reject("select exactly one")
	reject("requires no artifacts", "--empty")
	reused := strings.Replace(statement, sum("license"), sum("archive"), 1)
	write("provenance.json", strings.Replace(reused, "LICENSE", "source.tar", 1))
	reject("placeholder notice", "--evidence-dir", filepath.Dir(evidence))
	write("provenance.json", reused)
	write("LICENSE", "archive")
	reject("placeholder notice", "--evidence-dir", filepath.Dir(evidence))
	write("provenance.json", statement)
	write("LICENSE", "changed")
	reject("notice", "--evidence-dir", filepath.Dir(evidence))
}
