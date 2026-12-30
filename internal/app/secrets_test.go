package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/libencrypt/secretstoretest"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/store"
)

func TestSecretFilesReadsMode0600Secret(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmdb-api-key"), []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := secretFiles{dir: dir}
	secret, err := source.Secret("tmdb-api-key")
	if err != nil {
		t.Fatal(err)
	}
	if secret != "s3cret" {
		t.Fatalf("secret = %q, want trimmed s3cret", secret)
	}
}

func TestSecretFilesRefusesBroadPermissions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmdb-api-key"), []byte("s3cret"), 0o644); err != nil { // #nosec G306 -- test deliberately writes a group/other-readable secret to assert the refusal
		t.Fatal(err)
	}
	source := secretFiles{dir: dir}
	if _, err := source.Secret("tmdb-api-key"); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatalf("err = %v, want 0600 refusal", err)
	}
	// Stricter than 0600 is fine.
	if err := os.Chmod(filepath.Join(dir, "tmdb-api-key"), 0o400); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Secret("tmdb-api-key"); err != nil {
		t.Fatalf("0400 secret refused: %v", err)
	}
}

func TestSecretFilesMissingSecretIsCleanError(t *testing.T) {
	t.Parallel()
	source := secretFiles{dir: t.TempDir()}
	if _, err := source.Secret("tmdb-api-key"); err == nil || !strings.Contains(err.Error(), "unavailable") || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want unavailable", err)
	}
}

func TestSecretStoreAbsenceContract(t *testing.T) {
	t.Parallel()
	t.Run("secret-files", func(t *testing.T) {
		secretstoretest.AssertAbsence(t, secretFiles{dir: t.TempDir()})
	})
	t.Run("app-memory", func(t *testing.T) {
		secretstoretest.AssertAbsence(t, memSecretStore{})
	})
}

func TestSecretFilesRejectsEscapingRefs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	source := secretFiles{dir: dir}
	for _, ref := range []string{"", "../outside", "a/b", ".", "..", ".hidden"} {
		if _, err := source.Secret(ref); err == nil {
			t.Fatalf("ref %q accepted", ref)
		}
	}
}

func TestSecretFilesRefusesEmptySecret(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "blank"), []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := secretFiles{dir: dir}
	if _, err := source.Secret("blank"); err == nil {
		t.Fatal("empty secret accepted")
	}
}

// TestSecretFilesSetSecretRoundTripsAt0600 is FEAT-10 (invariant #5): the
// Console's setQBittorrentIngest password write lands in a 0600 file and reads
// back, and clearing it removes the file.
func TestSecretFilesSetSecretRoundTripsAt0600(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	source := secretFiles{dir: dir}

	if err := source.SetSecret("qbittorrent", "pw-123"); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	path := filepath.Join(dir, "qbittorrent")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("secret file mode = %v, want 0600", info.Mode().Perm())
	}
	got, err := source.Secret("qbittorrent")
	if err != nil || got != "pw-123" {
		t.Fatalf("round-trip = (%q, %v), want pw-123", got, err)
	}

	// Clearing removes the file (an anonymous endpoint keeps no stale secret).
	if err := source.SetSecret("qbittorrent", ""); err != nil {
		t.Fatalf("clear SetSecret: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("secret file still present after clear: %v", err)
	}

	// An escaping ref is refused, like the read path.
	if err := source.SetSecret("../escape", "x"); err == nil {
		t.Fatal("escaping ref accepted")
	}
}

func TestSecretFilesMoveSecretPublishesVerifiesThenDeletes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := secretFiles{dir: dir}
	if err := store.SetSecret("libenc-bundle-legacy", "old"); err != nil {
		t.Fatal(err)
	}
	if err := store.MoveSecret("libenc-bundle-legacy", "libenc-v2-owner-bundle", "old", "owner-bound"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Secret("libenc-v2-owner-bundle"); err != nil || got != "owner-bound" {
		t.Fatalf("destination = %q, %v", got, err)
	}
	if _, err := store.Secret("libenc-bundle-legacy"); err == nil {
		t.Fatal("verified source survived move")
	}
	// Crash-resume state: a matching destination plus source converges.
	if err := store.SetSecret("libenc-bundle-legacy", "old"); err != nil {
		t.Fatal(err)
	}
	if err := store.MoveSecret("libenc-bundle-legacy", "libenc-v2-owner-bundle", "old", "owner-bound"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSecret("libenc-bundle-legacy", "old"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSecret("libenc-v2-owner-bundle", "mismatch"); err != nil {
		t.Fatal(err)
	}
	if err := store.MoveSecret("libenc-bundle-legacy", "libenc-v2-owner-bundle", "old", "owner-bound"); err == nil {
		t.Fatal("destination mismatch moved source")
	}
	if got, err := store.Secret("libenc-bundle-legacy"); err != nil || got != "old" {
		t.Fatal("destination mismatch deleted recoverable source")
	}
	refs, err := store.SecretRefs("libenc-")
	if err != nil || len(refs) != 2 {
		t.Fatalf("refs = %v, %v", refs, err)
	}
}

func TestSecretFilesMoveSecretRejectsSymlinkSource(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "libenc-bundle-legacy")
	if err := os.Symlink(target, source); err != nil {
		t.Fatal(err)
	}
	store := secretFiles{dir: dir}
	if err := store.MoveSecret("libenc-bundle-legacy", "libenc-v2-owner-bundle", "secret", "owner-bound"); err == nil {
		t.Fatal("symlink source migrated")
	}
	// #nosec G304 -- target is created inside this test's private t.TempDir.
	if got, err := os.ReadFile(target); err != nil || string(got) != "secret" {
		t.Fatalf("target changed to %q, %v", got, err)
	}
}

// TestSecretFilesDurableWriteLeavesNoTempLeak checks the durable write (temp +
// rename) round-trips an overwrite and leaves no staging temp behind.
func TestSecretFilesDurableWriteLeavesNoTempLeak(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	source := secretFiles{dir: dir}

	if err := source.SetSecret("libenc-kek-lib", "v1"); err != nil {
		t.Fatalf("SetSecret v1: %v", err)
	}
	if err := source.SetSecret("libenc-kek-lib", "v2"); err != nil {
		t.Fatalf("SetSecret v2: %v", err)
	}
	got, err := source.Secret("libenc-kek-lib")
	if err != nil || got != "v2" {
		t.Fatalf("overwrite round-trip = (%q, %v), want v2", got, err)
	}
	temps, err := filepath.Glob(filepath.Join(dir, ".libsecret-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(temps) != 0 {
		t.Fatalf("durable-write temps leaked: %v", temps)
	}
}

// TestSecretFilesClearMissingDoesNotCreateDir checks the clear path stays
// idempotent for an absent secret and never creates or fsyncs a missing secrets
// directory (Gate A MED — ENCPRIV-6).
func TestSecretFilesClearMissingDoesNotCreateDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	source := secretFiles{dir: filepath.Join(dir, "never")}

	if err := source.SetSecret("libenc-kek-absent", ""); err != nil {
		t.Fatalf("clear of missing secret must succeed: %v", err)
	}
	if _, err := os.Stat(source.dir); !os.IsNotExist(err) {
		t.Fatalf("clear must not create the secrets dir: %v", err)
	}
}

func TestSecretFilesReportsSameVolumeKeyLocus(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	source := secretFiles{dir: filepath.Join(dataDir, "secrets"), dataDir: dataDir}
	if err := source.SetSecret("libenc-kek-library-local", "secret"); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	locus := source.SecretLocus("libenc-kek-library-local")
	if locus.Class != libencrypt.KeyLocusFileSameVolume {
		t.Fatalf("locus class = %q, want %q", locus.Class, libencrypt.KeyLocusFileSameVolume)
	}
	if !strings.Contains(locus.Disclosure, "disk theft is effectively whole-box theft") {
		t.Fatalf("disclosure = %q", locus.Disclosure)
	}
}

func TestBootstrapSetupTokenInstallsToken(t *testing.T) {
	t.Parallel()
	st, err := store.Open(context.Background(), t.TempDir(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := pairing.NewService(st, nil)

	token, err := bootstrapSetupToken(context.Background(), st, svc)
	if err != nil {
		t.Fatalf("bootstrapSetupToken: %v", err)
	}
	if len(token) != 48 {
		t.Fatalf("token length = %d, want 48", len(token))
	}
	if !svc.SetupRequired() {
		t.Fatal("bootstrap token was not installed")
	}
}

// TestAuditBootstrapRestartsAfterPartialOwnerWrite reproduces the 2026-09-26
// audit finding (CORE-0757): an earlier non-atomic setup committed the owner
// Profile and then stopped before enrolling the first device. A new process
// must still issue a setup token, complete setup through the normal route
// without duplicating the owner, and never issue a token again afterwards.
func TestAuditBootstrapRestartsAfterPartialOwnerWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := store.Open(ctx, dataDir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	partial, err := st.CreateProfile(ctx, "Owner", store.ProfileAdult, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileOwner(ctx, partial.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// New process: the partial owner must not suppress the setup token.
	st, err = store.Open(ctx, dataDir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	svc := pairing.NewService(st, nil)
	token, err := bootstrapSetupToken(ctx, st, svc)
	if err != nil {
		t.Fatalf("bootstrapSetupToken after partial write: %v", err)
	}
	if token == "" || !svc.SetupRequired() {
		t.Fatal("no setup token after a partial owner write; setup cannot resume")
	}
	resp, err := svc.Bootstrap(ctx, pairing.SetupRequest{Token: token, DeviceName: "Browser", ProfileName: "Owner"})
	if err != nil {
		t.Fatalf("Bootstrap after restart: %v", err)
	}
	if resp.ProfileID != string(partial.ID) {
		t.Fatalf("setup ProfileID = %q, want the partial owner %q", resp.ProfileID, partial.ID)
	}
	profiles, err := st.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 1 {
		t.Fatalf("profiles after recovery = %d, want 1 (no duplicate owner)", len(profiles))
	}
	if owner, err := st.OwnerProfile(ctx); err != nil || owner.ID != partial.ID {
		t.Fatalf("OwnerProfile = (%v, %v), want %s", owner.ID, err, partial.ID)
	}
	device, err := st.Device(ctx, store.DeviceID(resp.DeviceID))
	if err != nil {
		t.Fatalf("Device: %v", err)
	}
	if device.Role != store.DeviceRoleManager {
		t.Fatalf("device role = %q, want manager", device.Role)
	}
	if _, err := svc.Bootstrap(ctx, pairing.SetupRequest{Token: token, DeviceName: "Second"}); !errors.Is(err, pairing.ErrSetupTokenInvalid) {
		t.Fatalf("second Bootstrap = %v, want ErrSetupTokenInvalid", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// Next process after success: no token is ever reissued.
	st, err = store.Open(ctx, dataDir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc = pairing.NewService(st, nil)
	token, err = bootstrapSetupToken(ctx, st, svc)
	if err != nil {
		t.Fatalf("bootstrapSetupToken after setup: %v", err)
	}
	if token != "" || svc.SetupRequired() {
		t.Fatal("setup token reissued after successful setup")
	}
}

func TestFirstRunSetupURL(t *testing.T) {
	t.Parallel()
	got := firstRunSetupURL("http", "[::]:0", "a token")
	want := "http://127.0.0.1:0/web/setup?token=a+token"
	if got != want {
		t.Fatalf("setup URL = %q, want %q", got, want)
	}
}

// TestWriteFirstRunSetupBlock covers CORE-1603: the block is set apart by blank
// lines and puts the token-free LAN address before the tokened loopback URL.
func TestWriteFirstRunSetupBlock(t *testing.T) {
	pinContainer(t, false) // the expected text is the bare-host wording, also when tests run in a container
	var buf bytes.Buffer
	writeFirstRunSetupBlock(&buf, "http", "[::]:8800", "tok", []string{"http://192.168.1.20:8800/web/"})
	want := "\nBeamfall first-run setup\n" +
		"  From this network (no token needed): http://192.168.1.20:8800/web/\n" +
		"  From another device: open http://<this server's address>:8800/web/ (no token needed)\n" +
		"  On this machine: http://127.0.0.1:8800/web/setup?token=tok\n\n"
	if buf.String() != want {
		t.Fatalf("setup block = %q, want %q", buf.String(), want)
	}
	buf.Reset()
	writeFirstRunSetupBlock(&buf, "http", "127.0.0.1:9000", "tok", nil)
	if want := "\nBeamfall first-run setup\n  On this machine: http://127.0.0.1:9000/web/setup?token=tok\n\n"; buf.String() != want {
		t.Fatalf("loopback setup block = %q, want %q", buf.String(), want)
	}
}

// TestFirstRunSetupLogRedactsToken asserts the structured setup log line carries
// no token value. The tokened URL is for the operator console only;
// the slog record must match what Serve emits — the redacted URL — and must not
// contain the secret anywhere in its serialized form.
func TestFirstRunSetupLogRedactsToken(t *testing.T) {
	t.Parallel()
	const token = "deadbeefcafef00d1234567890abcdef"
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	logger.Info(
		"=== Beamfall first-run setup ===",
		"setupURL", firstRunSetupURLRedacted("http", "[::]:8800"),
		"headless", "BEAMFALL_ADMIN_PASSWORD",
	)
	line := buf.String()
	if strings.Contains(line, token) {
		t.Fatalf("setup log line leaked the token: %s", line)
	}
	if strings.Contains(line, "token="+token) || !strings.Contains(line, "token=REDACTED") {
		t.Fatalf("setup log line does not carry the redacted token marker: %s", line)
	}
}

// TestSecretFilesMoveSecretRefusesUnsafeOrDriftedState covers the move's
// refusal and resume branches: bad refs, a non-regular destination, a source
// that changed since the caller read it, an unreadable destination, and a
// move that already completed (source gone, destination matching).
func TestSecretFilesMoveSecretRefusesUnsafeOrDriftedState(t *testing.T) {
	t.Parallel()
	const src, dst = "libenc-bundle-legacy", "libenc-v2-owner-bundle"

	t.Run("invalid refs", func(t *testing.T) {
		store := secretFiles{dir: t.TempDir()}
		for _, refs := range [][2]string{{"", dst}, {src, ""}, {"../escape", dst}, {src, ".hidden"}, {src, src}} {
			if err := store.MoveSecret(refs[0], refs[1], "old", "new"); err == nil || !strings.Contains(err.Error(), "invalid secret move refs") {
				t.Fatalf("MoveSecret(%q, %q) = %v, want invalid refs", refs[0], refs[1], err)
			}
		}
	})

	t.Run("symlink destination", func(t *testing.T) {
		dir := t.TempDir()
		store := secretFiles{dir: dir}
		if err := store.SetSecret(src, "old"); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, "target")
		if err := os.WriteFile(target, []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, dst)); err != nil {
			t.Fatal(err)
		}
		if err := store.MoveSecret(src, dst, "old", "new"); err == nil {
			t.Fatal("symlink destination accepted")
		}
		if got, err := store.Secret(src); err != nil || got != "old" {
			t.Fatalf("source = %q, %v; want untouched", got, err)
		}
	})

	t.Run("source changed", func(t *testing.T) {
		store := secretFiles{dir: t.TempDir()}
		if err := store.SetSecret(src, "rotated"); err != nil {
			t.Fatal(err)
		}
		if err := store.MoveSecret(src, dst, "old", "new"); err == nil || !strings.Contains(err.Error(), "changed") {
			t.Fatalf("err = %v, want source-changed refusal", err)
		}
		if _, err := store.Secret(dst); err == nil {
			t.Fatal("changed source still published the destination")
		}
		if got, err := store.Secret(src); err != nil || got != "rotated" {
			t.Fatalf("source = %q, %v; want untouched", got, err)
		}
	})

	t.Run("unreadable destination", func(t *testing.T) {
		dir := t.TempDir()
		store := secretFiles{dir: dir}
		if err := store.SetSecret(src, "old"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, dst), []byte("new"), 0o644); err != nil { // #nosec G306 -- the over-broad mode is the condition under test
			t.Fatal(err)
		}
		if err := store.MoveSecret(src, dst, "old", "new"); err == nil || !strings.Contains(err.Error(), "0600") {
			t.Fatalf("err = %v, want destination mode refusal", err)
		}
		if got, err := store.Secret(src); err != nil || got != "old" {
			t.Fatalf("source = %q, %v; want untouched", got, err)
		}
	})

	t.Run("already completed", func(t *testing.T) {
		store := secretFiles{dir: t.TempDir()}
		if err := store.SetSecret(dst, "new"); err != nil {
			t.Fatal(err)
		}
		if err := store.MoveSecret(src, dst, "old", "new"); err != nil {
			t.Fatalf("completed move did not converge: %v", err)
		}
		if got, err := store.Secret(dst); err != nil || got != "new" {
			t.Fatalf("destination = %q, %v", got, err)
		}
	})

	t.Run("nothing to move", func(t *testing.T) {
		store := secretFiles{dir: t.TempDir()}
		if err := store.MoveSecret(src, dst, "old", "new"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("err = %v, want missing-source error", err)
		}
	})
}

// pinContainer fixes runningInContainer for one test.
func pinContainer(t *testing.T, contained bool) {
	t.Helper()
	previous := runningInContainer
	runningInContainer = func() bool { return contained }
	t.Cleanup(func() { runningInContainer = previous })
}

func TestLANSetupURLs(t *testing.T) {
	pinContainer(t, false)
	cidr := func(s string) net.Addr {
		ip, ipNet, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		ipNet.IP = ip
		return ipNet
	}
	addrs := []net.Addr{cidr("127.0.0.1/8"), cidr("192.168.4.3/24"), cidr("169.254.1.2/16"), cidr("fd00::5/64"), cidr("10.0.0.7/8")}
	got := lanSetupURLs("http", "0.0.0.0:8800", addrs)
	want := []string{"http://192.168.4.3:8800/web/", "http://10.0.0.7:8800/web/"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("wildcard bind = %v, want %v", got, want)
	}
	if got := lanSetupURLs("http", "[::]:8800", addrs); len(got) != 2 {
		t.Fatalf("IPv6 wildcard bind = %v, want the two IPv4 LAN URLs", got)
	}
	if got := lanSetupURLs("http", "127.0.0.1:8800", addrs); got != nil {
		t.Fatalf("loopback bind = %v, want none", got)
	}
}

func TestRemoteSetupHint(t *testing.T) {
	pinContainer(t, false)
	if got, want := remoteSetupHint("http", "0.0.0.0:8800"), "open http://<this server's address>:8800/web/ (no token needed)"; got != want {
		t.Fatalf("wildcard bind = %q, want %q", got, want)
	}
	if got := remoteSetupHint("https", "[::]:443"); got != "open https://<this server's address>:443/web/ (no token needed)" {
		t.Fatalf("IPv6 wildcard bind = %q", got)
	}
	if got := remoteSetupHint("http", "192.168.4.3:8800"); got != "" {
		t.Fatalf("specific bind = %q, want none", got)
	}
	if got := remoteSetupHint("http", "127.0.0.1:8800"); got != "" {
		t.Fatalf("loopback bind outside a container = %q, want none", got)
	}
}

// TestSetupHintsInContainer (CORE-1097): a container's interface addresses are
// unreachable from the LAN (the Unraid bridge-network report), so a wildcard
// bind in a container lists none of them and names the Docker host address to
// substitute, and a loopback bind in a container says it is unreachable and how
// to fix it. None of the hints carries a token.
func TestSetupHintsInContainer(t *testing.T) {
	bridge := &net.IPNet{IP: net.IPv4(172, 17, 0, 2), Mask: net.CIDRMask(16, 32)}
	loopback := &net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}
	pinContainer(t, true)

	if got := lanSetupURLs("http", "0.0.0.0:8800", []net.Addr{loopback, bridge}); got != nil {
		t.Fatalf("container wildcard bind listed %q, want no container addresses", got)
	}
	wildcard := remoteSetupHint("http", "0.0.0.0:8800")
	if !strings.Contains(wildcard, "http://<docker-host-address>:<published-port>/web/") || !strings.Contains(wildcard, "8800") {
		t.Fatalf("container wildcard bind = %q, want the Docker host substitution hint", wildcard)
	}
	loop := remoteSetupHint("http", "127.0.0.1:8800")
	if !strings.Contains(loop, "unreachable") || !strings.Contains(loop, "BEAMFALL_ADDR=0.0.0.0:8800") {
		t.Fatalf("container loopback bind = %q, want the unreachable hint", loop)
	}
	if got := remoteSetupHint("http", "192.168.4.3:8800"); got != "" {
		t.Fatalf("container specific-address bind = %q, want none", got)
	}
	for _, hint := range []string{wildcard, loop} {
		if strings.Contains(hint, "token=") {
			t.Fatalf("setup hint carries a token: %q", hint)
		}
	}
}
