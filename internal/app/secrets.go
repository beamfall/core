package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

const reviewDemoEnrollmentSecretRef = "review-demo-enrollment-key" // #nosec G101 -- name of a credential file reference, not a secret value

// metricsScrapeSecretRef names the /metrics scrape credential inside the 0600
// secrets directory (GCR-012-H).
const metricsScrapeSecretRef = "metrics-scrape-token" //nolint:gosec // the secret's file NAME, not its value.

// provisionMetricsScrapeToken mints this run's /metrics scrape credential and
// rewrites it to <DataDir>/secrets/metrics-scrape-token. SetSecret creates the
// directory 0700 and installs the value through a 0600 sibling temp + rename,
// so the file is replaced rather than appended to and a scraper reading
// concurrently never sees a torn value.
//
// The credential is fresh on every start, so a restart rotates it: a scraper
// must re-read the file after the server restarts rather than caching the value
// across runs. That is the deliberate trade — the alternative, persisting one
// token forever, turns a single disclosure into permanent access, and the file
// a scraper already has to read is the natural place to notice the rotation.
//
// The plaintext is returned to the caller and never logged.
func provisionMetricsScrapeToken(dataDir string) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("metrics scrape credential generation failed: %w", err)
	}
	token := hex.EncodeToString(raw[:])
	files := secretFiles{dir: filepath.Join(dataDir, "secrets"), dataDir: dataDir}
	if err := files.SetSecret(metricsScrapeSecretRef, token); err != nil {
		return "", fmt.Errorf("metrics scrape credential write failed: %w", err)
	}
	return token, nil
}

// bootstrapAdminPassword applies BEAMFALL_ADMIN_PASSWORD on first run only
// (ADR-0012 §8 headless setup). It is a no-op when the env var is unset/blank
// or when an admin password already exists — so a long-lived process keeping
// the env set never rotates a password the operator later changed. The
// plaintext is never logged.
func bootstrapAdminPassword(ctx context.Context, st *store.Store, logger *slog.Logger) error {
	password, ok := os.LookupEnv("BEAMFALL_ADMIN_PASSWORD")
	if !ok || strings.TrimSpace(password) == "" {
		return nil
	}
	set, err := st.AdminPasswordSet(ctx)
	if err != nil {
		return err
	}
	if set {
		// Already configured — never silently rotate from the environment.
		return nil
	}
	if err := st.SetAdminPassword(ctx, password, time.Now().UTC()); err != nil {
		// Name the variable: a refused value (too short, say) otherwise reads
		// as an unexplained startup failure.
		return fmt.Errorf("BEAMFALL_ADMIN_PASSWORD: %w", err)
	}
	logger.Info("admin password set from BEAMFALL_ADMIN_PASSWORD (first-run bootstrap)")
	return nil
}

var bootstrapAppSetupToken = bootstrapSetupToken

// bootstrapSetupToken generates and installs the one-time setup token until
// first-run setup has completed (ADR-0007 §2 / feature:first-run-setup-token).
// Setup is complete once an adult Profile and an enrolled Device exist, so a
// setup that stopped after its Profile write still gets a token on restart.
// The plaintext token is a credential — it is generated once and never stored
// on disk. On subsequent starts where setup is complete, this is a no-op so the
// log stays clean on every normal restart.
func bootstrapSetupToken(ctx context.Context, st *store.Store, svc *pairing.Service) (string, error) {
	complete, err := st.FirstRunSetupComplete(ctx)
	if err != nil {
		return "", err
	}
	if complete {
		return "", nil
	}
	// Setup not complete — generate a token so the operator can complete
	// first-run setup through the web UI /setup page.
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("setup token generation failed: %w", err)
	}
	token := hex.EncodeToString(raw[:])
	svc.SetBootstrapToken(token)
	return token, nil
}

// writeFirstRunSetupBlock prints the first-run setup addresses to the operator
// console, set apart by blank lines (CORE-1603). The token-free LAN addresses
// come first because they are what an owner on another device opens; the
// tokened loopback URL only works on the server itself. SEC-LOG-1: w is the
// console (stdout), never a structured log, since the URL carries the token.
func writeFirstRunSetupBlock(w io.Writer, scheme, listenAddr, token string, lanURLs []string) {
	_, _ = fmt.Fprint(w, "\nBeamfall first-run setup\n")
	for _, lanURL := range lanURLs {
		_, _ = fmt.Fprintf(w, "  From this network (no token needed): %s\n", lanURL)
	}
	// A bridged container's interface addresses are not the host's, so also
	// say which address to use from another device, or that a loopback bind
	// in a container cannot be reached from it at all (CORE-1097).
	if hint := remoteSetupHint(scheme, listenAddr); hint != "" {
		_, _ = fmt.Fprintf(w, "  From another device: %s\n", hint)
	}
	_, _ = fmt.Fprintf(w, "  On this machine: %s\n\n", firstRunSetupURL(scheme, listenAddr, token))
}

func firstRunSetupURL(scheme, listenAddr, token string) string {
	return fmt.Sprintf("%s://%s/web/setup?token=%s", scheme, setupURLHost(listenAddr), url.QueryEscape(token))
}

// firstRunSetupURLRedacted is the setup URL with the one-time bootstrap token
// value stripped — the form safe for structured logs. It mirrors the
// pairing-code rule: the secret is shown to the operator on the console, never
// carried in a persisted/shipped log line. The full tokened URL goes to stdout
// via firstRunSetupURL.
func firstRunSetupURLRedacted(scheme, listenAddr string) string {
	return fmt.Sprintf("%s://%s/web/setup?token=REDACTED", scheme, setupURLHost(listenAddr))
}

// setupURLHost normalizes a bound listen address into the host:port the operator
// dials — wildcard/unspecified hosts collapse to loopback.
func setupURLHost(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		host = "127.0.0.1"
		port = "2326"
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// lanSetupURLs lists the token-free /web/ address a browser on the local
// network can open to finish first-run setup (CORE-1105, CORE-1097). It returns
// nothing unless the server listens on every interface; addrs are the machine's
// interface addresses, and only non-loopback, non-link-local IPv4 ones are used.
// Inside a container those addresses are the container's own, which a LAN
// browser cannot reach, so it lists none and remoteSetupHint names the address
// to substitute instead (CORE-1097).
func lanSetupURLs(scheme, listenAddr string, addrs []net.Addr) []string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil || !wildcardHost(host) || runningInContainer() {
		return nil
	}
	var urls []string
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipNet.IP.To4()
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			continue
		}
		urls = append(urls, fmt.Sprintf("%s://%s/web/", scheme, net.JoinHostPort(ip.String(), port)))
	}
	return urls
}

// remoteSetupHint says how to reach first-run setup from another device
// (CORE-1097), or is empty when there is nothing to add. Interface addresses
// can be unreachable from the LAN, as in a bridged container, so a wildcard
// bind names the token-free pattern with the host's address to substitute; in
// a container that is the Docker host's address and published port. A loopback
// bind inside a container cannot be reached from outside it at all, so the
// hint says so and how to fix it. No hint carries the setup token.
func remoteSetupHint(scheme, listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return ""
	}
	contained := runningInContainer()
	ip := net.ParseIP(host)
	switch {
	case wildcardHost(host) && contained:
		return fmt.Sprintf("open %s://<docker-host-address>:<published-port>/web/ (no token needed; use the host port published for container port %s)", scheme, port)
	case wildcardHost(host):
		return fmt.Sprintf("open %s://<this server's address>:%s/web/ (no token needed)", scheme, port)
	case contained && ip != nil && ip.IsLoopback():
		return fmt.Sprintf("unreachable: the server listens on %s inside a container; set BEAMFALL_ADDR=0.0.0.0:%s and publish the port, then open %s://<docker-host-address>:<published-port>/web/", listenAddr, port, scheme)
	}
	return ""
}

func wildcardHost(host string) bool {
	return host == "" || host == "0.0.0.0" || host == "::"
}

// containerMarkers are the files Docker and Podman create in every container.
var containerMarkers = []string{"/.dockerenv", "/run/.containerenv"}

// runningInContainer reports whether the server runs inside a container; a
// variable so tests can pin either answer.
var runningInContainer = func() bool {
	for _, marker := range containerMarkers {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	return false
}

func configureReviewDemoEnrollment(cfgProfileID string, dataDir string, svc *pairing.Service, logger *slog.Logger) error {
	key, err := (secretFiles{dir: filepath.Join(dataDir, "secrets")}).Secret(reviewDemoEnrollmentSecretRef)
	if err != nil {
		return fmt.Errorf("review demo enrollment key unavailable: %w", err)
	}
	if len(strings.TrimSpace(key)) < 16 {
		return fmt.Errorf("review demo enrollment key must be at least 16 characters")
	}
	if err := svc.SetDemoEnrollment(pairing.DemoEnrollment{
		Key:       key,
		ProfileID: store.ProfileID(strings.TrimSpace(cfgProfileID)),
	}); err != nil {
		return fmt.Errorf("review demo enrollment configuration invalid: %w", err)
	}
	logger.Info("review demo enrollment enabled", "profileID", strings.TrimSpace(cfgProfileID))
	return nil
}

// secretFiles resolves scraper AuthRefs to one-secret-per-file entries under
// <DataDir>/secrets/<authref> (CLAUDE.md invariant 5: secrets live in 0600
// files or platform secure stores, never plaintext config). A missing or
// over-permissive file is a clean error at use time — never a boot failure,
// because most scrapers run unauthenticated and a server without a TMDB key
// must still start.
type secretFiles struct {
	dir     string
	dataDir string
}

// Secret implements scrape.CredentialSource.
func (f secretFiles) Secret(ref string) (string, error) {
	// AuthRefs are plugin data: refuse anything that could escape the
	// secrets directory or address a hidden file.
	if ref == "" || ref != filepath.Base(ref) || strings.HasPrefix(ref, ".") {
		return "", fmt.Errorf("invalid credential ref %q", ref)
	}
	path := filepath.Join(f.dir, ref)
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("credential %q unavailable: %w", ref, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("credential file %s must be a regular file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("credential file %s must be mode 0600 — refusing group/other-accessible secret", path)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- ref is validated above as a bare file name inside the operator-configured credential dir, and the file must be a regular 0600 file
	if err != nil {
		return "", err
	}
	secret := strings.TrimSpace(string(data))
	if secret == "" {
		return "", fmt.Errorf("credential file %s is empty", path)
	}
	return secret, nil
}

// SecretLimited reads one secret only after the opened descriptor proves it
// is a regular 0600 file within maxBytes. Live-source configuration uses this
// seam so a planted but otherwise well-formed secret cannot force an unbounded
// allocation before the plugin applies its own field limits.
func (f secretFiles) SecretLimited(ref string, maxBytes int64) (string, error) {
	if ref == "" || ref != filepath.Base(ref) || strings.HasPrefix(ref, ".") || maxBytes <= 0 {
		return "", fmt.Errorf("invalid bounded credential ref %q", ref)
	}
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	entry, err := root.Lstat(ref)
	if err != nil {
		return "", err
	}
	if !entry.Mode().IsRegular() || entry.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("credential %q must be a regular mode-0600 file", ref)
	}
	if entry.Size() > maxBytes {
		return "", fmt.Errorf("credential %q exceeds its size limit", ref)
	}
	file, err := openBoundedSecretFile(root, ref)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	// Bind the descriptor to the exact regular entry approved above. Root-scoped
	// open prevents an exchanged symlink from escaping the secret directory;
	// SameFile also refuses an in-directory symlink or replacement that lands in
	// the Lstat/open window. Only this descriptor is ever read.
	if !info.Mode().IsRegular() || !os.SameFile(entry, info) || info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("credential %q must be a regular mode-0600 file", ref)
	}
	if info.Size() > maxBytes {
		return "", fmt.Errorf("credential %q exceeds its size limit", ref)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > maxBytes {
		return "", fmt.Errorf("credential %q exceeds its size limit", ref)
	}
	secret := strings.TrimSpace(string(data))
	if secret == "" {
		return "", fmt.Errorf("credential %q is empty", ref)
	}
	return secret, nil
}

var openBoundedSecretFile = func(root *os.Root, ref string) (*os.File, error) {
	return root.OpenFile(ref, os.O_RDONLY, 0)
}

// SetSecret writes a secret to its 0600 file under the secrets directory
// (invariant #5: secrets live in secure stores / 0600 files, never plaintext
// config). It is the write half of Secret, used by the Console's
// setQBittorrentIngest mutation to persist the qBittorrent password without it
// ever touching the catalog database or a log line. An empty value clears the
// secret (removes the file), which an anonymous endpoint wants. The directory
// is created 0700 if absent.
func (f secretFiles) SetSecret(ref, value string) error {
	if ref == "" || ref != filepath.Base(ref) || strings.HasPrefix(ref, ".") {
		return fmt.Errorf("invalid credential ref %q", ref)
	}
	path := filepath.Join(f.dir, ref)
	if strings.TrimSpace(value) == "" {
		// Clear: an endpoint configured with no password must not keep a stale
		// secret. A missing file is already "no secret", so absence is success
		// and needs no directory to fsync. A real removal is made durable by
		// fsyncing the parent so the unlink survives a crash — the rewrap journal
		// clear depends on this.
		if err := os.Remove(path); err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		return syncDir(f.dir)
	}
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return err
	}
	// Durably write via a 0600 sibling temp + rename: a reader never sees a
	// partial secret, a crash never leaves a torn file, and the committed value
	// survives a crash (fsync the file before rename, the directory after). This
	// crash-consistency is what the KEK/bundle commits and the rewrap journal
	// rely on.
	tmp, err := os.CreateTemp(f.dir, ".libsecret-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := writeAndSyncSecret(tmp, value); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return syncDir(f.dir)
}

// SecretRefs inventories flat secret names for crash-resumable libencrypt ref
// migration. It never reads values; suspicious non-regular entries remain in
// the inventory so migration fails closed when it tries to inspect them.
func (f secretFiles) SecretRefs(prefix string) ([]string, error) {
	entries, err := os.ReadDir(f.dir)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	refs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			refs = append(refs, entry.Name())
		}
	}
	return refs, nil
}

// ClearPluginSecrets removes all persisted plugin-scoped secret files belonging
// to pluginID while ignoring non-matching or malformed entries.
func (f secretFiles) ClearPluginSecrets(pluginID string) error {
	entries, err := os.ReadDir(f.dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	target := plugin.ID(pluginID)
	for _, entry := range entries {
		owner, _, parseErr := plugin.ParseScopedCredentialRef(entry.Name())
		if parseErr != nil || owner != target {
			continue
		}
		if err := f.SetSecret(entry.Name(), ""); err != nil {
			return err
		}
	}
	return nil
}

// MoveSecret copy-verifies-publishes dst before durably deleting src. The
// expected values make a changed source or destination a fail-closed mismatch;
// repeating after a crash between publication and deletion converges safely.
func (f secretFiles) MoveSecret(src, dst, expectedSource, destination string) error {
	if src == "" || src != filepath.Base(src) || strings.HasPrefix(src, ".") ||
		dst == "" || dst != filepath.Base(dst) || strings.HasPrefix(dst, ".") || src == dst {
		return errors.New("invalid secret move refs")
	}
	if err := requireRegularSecretPath(filepath.Join(f.dir, src), false); err != nil {
		return err
	}
	if err := requireRegularSecretPath(filepath.Join(f.dir, dst), false); err != nil {
		return err
	}
	dstValue, dstErr := f.Secret(dst)
	if dstErr == nil {
		if dstValue != strings.TrimSpace(destination) {
			return fmt.Errorf("secret move destination %q mismatch", dst)
		}
	} else if !os.IsNotExist(unwrapSecretFileError(dstErr)) {
		return dstErr
	}
	srcValue, srcErr := f.Secret(src)
	if srcErr != nil {
		if dstErr == nil && os.IsNotExist(unwrapSecretFileError(srcErr)) {
			return nil
		}
		return srcErr
	}
	if srcValue != strings.TrimSpace(expectedSource) {
		return fmt.Errorf("secret move source %q changed", src)
	}
	if dstErr != nil {
		if err := f.SetSecret(dst, destination); err != nil {
			return err
		}
		verified, err := f.Secret(dst)
		if err != nil || verified != strings.TrimSpace(destination) {
			return fmt.Errorf("secret move destination %q verification failed: %w", dst, err)
		}
	}
	return f.SetSecret(src, "")
}

func requireRegularSecretPath(path string, required bool) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && !required {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("secret move path %s is not a regular file", path)
	}
	return nil
}

func unwrapSecretFileError(err error) error {
	for err != nil {
		u := errors.Unwrap(err)
		if u == nil {
			return err
		}
		err = u
	}
	return nil
}

// writeAndSyncSecret writes value to tmp at 0600 and fsyncs it. The explicit
// Chmod re-asserts the mode: an O_CREATE perm is umask-masked, so a
// umask-narrowed temp could otherwise keep wider bits. Closes tmp on return.
func writeAndSyncSecret(tmp *os.File, value string) error {
	defer tmp.Close()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.WriteString(value); err != nil {
		return err
	}
	return tmp.Sync()
}

// syncDir fsyncs a directory so a rename/unlink of one of its entries is durable.
func syncDir(dir string) error {
	d, err := os.Open(dir) // #nosec G304 -- dir is the operator-configured credential directory (f.dir), never request input
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		_ = d.Close()
		return err
	}
	return d.Close()
}

func (f secretFiles) SecretLocus(ref string) libencrypt.KeyLocusInfo {
	if ref == "" || ref != filepath.Base(ref) || strings.HasPrefix(ref, ".") {
		return libencrypt.KeyLocusInfo{Class: libencrypt.KeyLocusUnknown}
	}
	if sameVolume(f.dataDir, f.dir) {
		return libencrypt.KeyLocusInfo{
			Class:      libencrypt.KeyLocusFileSameVolume,
			Disclosure: libencrypt.KeyLocusSameVolumeDisclosure,
		}
	}
	return libencrypt.KeyLocusInfo{
		Class:      libencrypt.KeyLocusFileSeparateVolume,
		Disclosure: libencrypt.KeyLocusSeparateVolumeDisclosure,
	}
}

func sameVolume(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	aInfo, aErr := os.Stat(a)
	bInfo, bErr := os.Stat(b)
	if aErr == nil && bErr == nil {
		aStat, aOK := aInfo.Sys().(*syscall.Stat_t)
		bStat, bOK := bInfo.Sys().(*syscall.Stat_t)
		if aOK && bOK {
			return aStat.Dev == bStat.Dev
		}
	}
	rel, err := filepath.Rel(a, b)
	return err == nil && rel != "." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".."
}
