// Package config loads the small bootstrap configuration needed before the app starts.
package config

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

const qbittorrentRoutingHelp = `qBittorrent category->Library map, e.g. "inbox=lib-a,archive=lib-b"`

// Config contains process-level settings for a Beamfall server instance.
type Config struct {
	Addr       string
	DataDir    string
	ServerName string
	// NodeHostListen is the bind address of the node-facing mTLS SESSION
	// listener (ADR-0129 §5: the node dials the main). Empty (the default)
	// DISABLES it, so single-machine installs are unaffected; set via
	// BEAMFALL_NODEHOST_LISTEN to host Origin Nodes.
	NodeHostListen       string
	PublicMetrics        bool
	Discovery            DiscoveryConfig
	StreamTokenKey       []byte
	SeedDevelopmentData  bool
	SeedProfile          string
	ReviewDemoEnrollment ReviewDemoEnrollmentConfig
	// AllowConformanceSeed gates the test/dev-only `--seed=conformance` profile
	// (the deterministic corpus world over a fixed clock + fixed Stream-Token
	// key). It is set only by BEAMFALL_ALLOW_CONFORMANCE_SEED=1 so a normal
	// production serve can never boot the seeded world (hard invariant: seeding
	// stays test/dev-only).
	AllowConformanceSeed bool
	// AllowTestSeed gates the test/dev-only acceptance seed profile and
	// --seed-development-data. Both plant publicly known PIN/secret/admin-
	// password credentials, so they hard-refuse to boot unless this is set
	// (--allow-test-seed / BEAMFALL_ALLOW_TEST_SEED=1). A production config
	// leaves it unset, so a normal serve can never plant the known-credential
	// world (the known credentials are only safe on a non-production host).
	AllowTestSeed       bool
	AllowNetworkDataDir bool
	// CoreOnly disables compiled first-party plugin bundles and hooks so the
	// server boots as a pure domain-agnostic kernel loading only dynamic addons.
	CoreOnly bool
	// TranscodeCap is the per-server concurrent-transcode cap (ADR-0010 §6
	// admission control; ADR-0013 resource governance).
	TranscodeCap int
	// HLSOnDemand skips encoding an adjacent quality until requested.
	HLSOnDemand bool
	// ProcessCap bounds every FFmpeg-holding playback session, including
	// copied-video and audio-only ones that cost no transcode slot (0 = unbounded).
	ProcessCap int
	// EgressBudgetKbps is the server's playback egress budget; reservations may
	// reach 80% of it (0 = unbounded).
	EgressBudgetKbps int
	// StorageReadBudgetKbps is the source-storage (NAS) read budget (0 = unbounded).
	StorageReadBudgetKbps int
	// TranscodeCapExplicit records that BEAMFALL_TRANSCODE_CAP or
	// --transcode-cap set TranscodeCap, so it overrides the Console-stored cap.
	TranscodeCapExplicit bool
	// TranscodeScratchDir is the ephemeral working directory for live HLS
	// transcodes. Empty input normalizes to <DataDir>/transcode.
	TranscodeScratchDir string
	// TranscodeScratchDirExplicit records that a non-empty BEAMFALL_TRANSCODE_TMP
	// or --transcode-tmp set TranscodeScratchDir, so it overrides the
	// Console-stored temp directory.
	TranscodeScratchDirExplicit bool
	// TranscodeScratchMaxBytes caps concurrent live-HLS scratch reservations.
	// Zero leaves capacity governed by free-space headroom only.
	TranscodeScratchMaxBytes uint64
	// Offline pack limits apply to new builds only. Zero leaves each limit unset.
	OfflinePackGlobalBytes  uint64
	OfflinePackProfileBytes uint64
	OfflinePackDeviceBytes  uint64
	OfflinePackMinFreeBytes uint64
	// TranscodeScratchHeadroomBytes is the free space live HLS must preserve.
	// Zero derives max(5 GiB, 10% of the scratch filesystem).
	TranscodeScratchHeadroomBytes uint64
	// TranscodeSegmentStore is where live HLS media segments are held: "memory"
	// (bounded in-process store with disk fallback), "disk" (the scratch
	// directory) or "auto" (memory when enough is available at startup).
	// Empty normalizes to "auto" (CORE-4030).
	TranscodeSegmentStore string
	// TranscodeMemoryMaxBytes caps the in-process segment store. Zero derives
	// min(2 GiB, an eighth of available memory) at startup, leaving the
	// garbage collector headroom (CORE-4036).
	TranscodeMemoryMaxBytes uint64
	// PrewarmMode optionally overrides the Console-stored global speculative
	// pre-warm default ("off", "metadata", or "transcode") when set via
	// BEAMFALL_PREWARM_MODE. Empty leaves the Console-stored default in control.
	PrewarmMode string
	// LogLevel controls the server's operator-facing slog threshold.
	LogLevel slog.Level
	// GenerationWorkers is the background generation worker-pool size and
	// BackgroundCPUBudget caps concurrent background generation slots (ADR-0013
	// §2 resource governance for weak hardware). GenerationNiceness is the Unix
	// niceness applied to background FFmpeg generation processes on Linux so a
	// transcode (run at normal priority) always wins the CPU. All three default
	// to honest low-power values suitable for Celeron/N100-class boxes; an
	// operator with stronger hardware raises them. Realtime transcode is never
	// niced or budgeted — it preempts generation (the existing invariant).
	GenerationWorkers   int
	BackgroundCPUBudget int
	GenerationNiceness  int
	// PlaybackCacheBudgetBytes is the disk budget the precomputed-playback-
	// rendition cache is governed by (ADR-0057 §4: disk-backed, budget-governed,
	// disposable). It defaults to DefaultPlaybackCacheBudgetBytes so precomputed
	// and composed-picture renditions work out of the box; an explicit 0 disables
	// the cache controls entirely — no eviction or composed-render Schedule is
	// seeded and the Console reports the cache unconfigured.
	// HotSegmentCacheBytes bounds the in-RAM hot-segment fan-out cache (§4: bounded
	// RAM only for hot segments, never whole-media residency); 0 keeps every
	// precomputed segment disk-served.
	PlaybackCacheBudgetBytes int64
	HotSegmentCacheBytes     int64
	// PlaybackCacheBudgetExplicit is true when the flag or environment set
	// PlaybackCacheBudgetBytes. An explicit budget is an exact cap; the
	// default is also held to a share of the cache volume's free disk
	// (CORE-4029). Disk-pressure shrink applies either way.
	PlaybackCacheBudgetExplicit bool

	// EventsRetentionDays is the age cutoff for time-based events.db compaction
	//: auth-attempt bookkeeping older than this is pruned by
	// the daily events-compaction job, alongside already-expired Stream-Token
	// ledger rows. Default 180 days; <= 0 falls back to the default. The audit log
	// (activity_entry, append-only per ADR-0012 §11) and engagement events (the
	// canonical projection source) are never pruned regardless of this value.
	EventsRetentionDays int

	// TrashEnabled is the server-side trash switch (hard invariant 6; ADR-0005:
	// trash ships ON by default). While disabled, autonomous destruction paths
	// skip; already-trashed items stay restorable and expired trash still
	// purges. Changing it requires a restart (v1 — no live toggle).
	TrashEnabled bool

	// AgentAccess caps the admin API token tiers the server accepts
	// (CORE-4044): "off" (the default) accepts cli tokens only and hides the
	// agent fields; "diagnostics" also accepts diagnostics tokens; "agent"
	// accepts every tier. Set only by configuration, never through the API.
	AgentAccess string
	// AgentAllowProfiles lets diagnosticsBundle carry runtime profiles
	// (CORE-4044). Off by default.
	AgentAllowProfiles bool

	// StallDiagnosis configures in-memory playback stall sampling (CORE-3842):
	// on by default, every 15 seconds, kept for 6 hours, never sent off the
	// server.
	StallDiagnosis StallDiagnosisConfig

	// PushRegistrationEnabled enables device push registration and dispatch
	// through the transports configured in the server's protected secrets directory.
	// The in-app inbox works independently of this default-off flag.
	PushRegistrationEnabled bool
	// PodcastAppleChart enables the top-shows chart in the Trending directory
	// (CORE-3554). Default true; set BEAMFALL_PODCAST_APPLE_CHART=false to opt out.
	PodcastAppleChart bool

	// --- qBittorrent ingest ---
	// QBittorrentURL is the qBittorrent Web API base, e.g.
	// "http://localhost:8080". Empty disables ingest entirely (the poll job
	// becomes a no-op). Operator-configured; points at the operator's own
	// LAN/localhost service.
	// SubtitleSearchProviders lists the online subtitle providers the operator
	// enabled (CORE-1690). Empty, the default, makes no outbound subtitle request
	// at all. The only provider today is "opensubtitles"; its API key lives in
	// <data-dir>/secrets/opensubtitles-api-key (0600), never in config.
	SubtitleSearchProviders []string
	QBittorrentURL          string
	// QBittorrentUsername authenticates the Web API session. The password is
	// never config — it lives in <DataDir>/secrets/qbittorrent (0600,
	// invariant 5), resolved at app start, never logged.
	QBittorrentUsername string
	// QBittorrentRouting maps qBittorrent category -> Library ID. A category
	// absent here is unrouted: ignored and listed, never guessed (ADR-0020 §3 —
	// a misroute is a Reveal-contract incident). The Console owns the rich
	// editor later; this is the server-side seed.
	QBittorrentRouting map[string]string

	// RemoteAccess holds the two server-side remote-access paths (ADR-0012 §1
	// direct HTTPS + ACME; ADR-0018/0025 self-hosted relay carrier).
	RemoteAccess RemoteAccessConfig

	// HardwareAcceleration reports the video accelerators the startup probe
	// VERIFIED working, not a faith-based static list. It is not
	// loaded from env/file — the app runs the test-drive probe at boot and sets
	// this field on the live config so the Console (and logs) report only
	// accelerators whose trivial encode actually succeeded. The zero value
	// (empty Working) means software-only transcode, a normal outcome on a box
	// with no usable hardware encoder.
	HardwareAcceleration HardwareAccelReport

	// FFmpegHardeningShimPath is the beamfall binary the FFmpeg hardening shim
	// re-execs (ADR-0012 §10: per-process rlimits + Linux landlock confinement).
	// Like HardwareAcceleration it is NOT loaded from env/file — the real `serve`
	// entrypoint sets it to its own executable at boot so only the running server
	// hardens its ffmpeg spawns. It is intentionally left empty when app.New is
	// driven by a test binary, so a test never re-execs itself as a "shim" and
	// recurses into its own suite. Empty means un-hardened direct exec.
	FFmpegHardeningShimPath string
	// IntegrationWorkerHardeningShimPath is the beamfall binary the Integration
	// Worker shim re-execs (ADR-0058 §4: worker rlimits). It follows the same
	// entrypoint-only rule as FFmpegHardeningShimPath.
	IntegrationWorkerHardeningShimPath string

	// Role is the process authority posture (ADR-0123 §2, Origin Nodes). The
	// default is Main (the sole catalog authority + Stream-Token issuer). Setting
	// --attached makes this an Attached Origin Node: it performs byte-local work
	// (Identification/transcode/file-mutation) but refuses to author catalog rows,
	// issue Stream Tokens, or author engagement. It is operator infrastructure
	// config, not a person's device.
	Role serverrole.Role

	// JellyfinCompat is the dark-by-default compatibility route group. Admission
	// is bound to transport RemoteAddr; proxy headers are honored only for an
	// explicitly trusted proxy CIDR.
	JellyfinCompat JellyfinCompatConfig

	// OIDC configures first-party OpenID Connect Single Sign-On for web sign-in.
	// Disabled by default until Enabled is true.
	OIDC OIDCConfig
}

type JellyfinCompatConfig struct {
	Enabled           bool
	AllowedCIDRs      []string
	TrustedProxyCIDRs []string
}

type OIDCConfig struct {
	Enabled               bool
	ProviderName          string
	Issuer                string
	ClientID              string
	ClientSecret          string `json:"-"`
	RedirectURL           string
	Scopes                []string
	AllowInsecureLoopback bool
}

// HardwareAccelReport is the verified-working hardware-acceleration result the
// startup probe records. The accelerator names mirror the closed
// vocabulary the ffmpeg probe emits ("qsv", "vaapi", "nvenc", "videotoolbox", and
// "amf" on Windows);
// config holds them as plain strings so this bootstrap package stays decoupled
// from internal/ffmpeg. Working lists them in the order they were probed;
// empty means software-only.
type HardwareAccelReport struct {
	Working []string
	Results []HardwareAccelProbe
	// RenderNodes are the DRM render nodes found at startup and RenderNode is
	// the one QSV/VA-API probe, tone-map and encode use (CORE-2092). They are
	// for the startup log and internal diagnostics only and are never copied
	// onto the API.
	RenderNodes []RenderNodeReport
	RenderNode  string
}

// RenderNodeReport is one DRM render node and the PCI identity behind it.
// Vendor is "intel", "amd", "nvidia" or "" for another vendor.
type RenderNodeReport struct {
	Path     string `json:"path"`
	Vendor   string `json:"vendor"`
	VendorID string `json:"vendorId"`
	DeviceID string `json:"deviceId"`
}

// HardwareAccelProbe is one sanitized accelerator probe status. Status is one
// of "unavailable", "configured-but-failed", or "working".
type HardwareAccelProbe struct {
	Accelerator string `json:"accelerator"`
	Status      string `json:"status"`
	// HEVC reports that the accelerator's HEVC encoder passed its own probe
	// encode, separately from the H.264 verdict in Status.
	HEVC bool `json:"hevc"`
	// AV1 reports that the accelerator's AV1 encoder passed its own probe
	// encode, and LowPower that the accelerator encodes only in low-power
	// mode (CORE-2094). Internal report only, never copied onto the API.
	AV1      bool `json:"av1"`
	LowPower bool `json:"lowPower"`
}

// HEVC lists the working accelerators whose HEVC encoder was also verified, in
// probe order.
func (r HardwareAccelReport) HEVC() []string {
	var out []string
	for _, probe := range r.Results {
		if probe.Status == "working" && probe.HEVC {
			out = append(out, probe.Accelerator)
		}
	}
	return out
}

// AV1 lists the working accelerators whose AV1 encoder was also verified, in
// probe order.
func (r HardwareAccelReport) AV1() []string {
	var out []string
	for _, probe := range r.Results {
		if probe.Status == "working" && probe.AV1 {
			out = append(out, probe.Accelerator)
		}
	}
	return out
}

// LowPower lists the working accelerators that encode only in low-power mode.
func (r HardwareAccelReport) LowPower() []string {
	var out []string
	for _, probe := range r.Results {
		if probe.Status == "working" && probe.LowPower {
			out = append(out, probe.Accelerator)
		}
	}
	return out
}

// ReviewDemoEnrollmentConfig enables the App Review demo enrollment grant.
// The key itself is a credential and never lives here; when enabled, app.New
// reads it from <DataDir>/secrets/review-demo-enrollment-key (0600).
type ReviewDemoEnrollmentConfig struct {
	Enabled   bool
	ProfileID string
}

// SoftwareOnly reports whether the probe verified no hardware accelerator, so
// transcode falls back to software (libx264). Not an error — software is always
// available.
func (r HardwareAccelReport) SoftwareOnly() bool {
	return len(r.Working) == 0
}

// RemoteAccessConfig configures how the server is reachable from outside the
// LAN. The two paths are independent and may both be off (the default — a
// LAN-only server). Neither path holds a secret in this struct: the relay's
// shared HMAC secret (same value as relayd --token-file) lives in
// <DataDir>/secrets/relay-token (0600, invariant 5), resolved at use time to
// mint a single-use carrier token per dial, and never logged (ADR-0018
// byte-blindness).
type RemoteAccessConfig struct {
	DirectHTTPS DirectHTTPSConfig
	Relay       RelayConfig
}

// DirectHTTPSConfig is the direct-HTTPS + ACME path. When a
// PublicDomain is set the server obtains and serves an autocert-managed TLS
// certificate for it; the private key and ACME client live on this server and
// nowhere else.
type DirectHTTPSConfig struct {
	// PublicDomain is the FQDN ACME issues a certificate for, e.g.
	// "media.example.com". Empty disables direct HTTPS entirely (the server
	// keeps serving plain HTTP on Addr — LAN-only).
	PublicDomain string
	// ACMETermsAccepted records the operator's acceptance of the ACME CA's
	// Terms of Service. autocert refuses to register an ACME account without
	// it, so direct HTTPS stays disabled until the operator opts in — an
	// honest gate, never auto-accepted on the operator's behalf.
	ACMETermsAccepted bool
	// ACMECacheDir is where autocert persists issued certificates and the ACME
	// account key (0700). Empty defaults to <DataDir>/acme.
	ACMECacheDir string
}

// RelayConfig is the self-hosted relay carrier path (ADR-0018/0025). The
// server dials OUT to the operator's relay and registers its public host; the
// relay forwards inbound connections byte-blind (it never terminates TLS).
type RelayConfig struct {
	// Endpoint is the relay's carrier address the server dials out to, e.g.
	// "relay.example.com:9443". Empty uses the connection saved by `beamfall
	// relay connect`, and disables the relay path without one. The shared HMAC
	// secret the registration's carrier tokens are minted from (same value as
	// relayd --token-file) is NOT here — it lives in
	// <DataDir>/secrets/relay-token (0600), resolved at use time.
	Endpoint string
	// PublicHost is the SNI hostname the relay routes inbound connections by
	// (the host clients reach the server at through the relay). Empty defaults
	// to DirectHTTPS.PublicDomain when that is set; otherwise the relay path is
	// misconfigured (validated at use time, not boot — a LAN server must boot
	// without remote access configured).
	PublicHost string
	// TLSBundle is the certificate-only PEM chain for the relay backend.
	TLSBundle string
	// CAFile optionally pins the relay carrier CA. Empty uses system roots.
	CAFile string
	// Transport selects the carrier wire transport. "tcp" is the compatible
	// v1 TLS/yamux carrier; "quic" is the ADR-0018 v2 carrier with independent
	// per-stream flow control.
	Transport string
	// YamuxStreamWindowBytes overrides the v1 (tcp) carrier's per-stream yamux
	// receive window, which bounds relayed upload throughput (the relay's own
	// --yamux-stream-window-bytes bounds downloads). 0 uses the 4 MiB default
	// shared with the relay; set it to the relay's value when the relay
	// overrides its default. Positive values must be at least 256 KiB, yamux's
	// initial window. Ignored for the quic transport.
	YamuxStreamWindowBytes int
}

// MinRelayYamuxStreamWindowBytes is yamux's initial stream window; the
// multiplexer refuses a smaller maximum.
const MinRelayYamuxStreamWindowBytes = 256 * 1024

// Relay carrier transports. Auto, the default, tries QUIC at the relay
// endpoint and connects over TLS/TCP when QUIC gets no answer (CORE-2283);
// the explicit values use that carrier only.
const (
	RelayTransportAuto = "auto"
	RelayTransportTCP  = "tcp"
	RelayTransportQUIC = "quic"
)

// DiscoveryConfig controls unauthenticated LAN service discovery.
type DiscoveryConfig struct {
	Enabled bool
}

// DefaultPlaybackCacheBudgetBytes is the default disk budget of the
// precomputed playback rendition cache: 20 GiB, roughly a thousand composed
// four-minute renditions at the composed rung's 1.5 Mb/s.
const DefaultPlaybackCacheBudgetBytes int64 = 20 << 30

// Default returns the local development configuration.
func Default() Config {
	return Config{
		Addr:         "127.0.0.1:2326",
		DataDir:      ".beamfall",
		ServerName:   "Beamfall",
		Discovery:    DiscoveryConfig{Enabled: true},
		TranscodeCap: 4,
		ProcessCap:   16,
		// Low-power defaults: one generation worker, one
		// background-CPU budget slot, and a niced (de-prioritized) FFmpeg so a
		// Celeron/N100-class box stays responsive. Stronger hardware raises these.
		GenerationWorkers:   1,
		BackgroundCPUBudget: 1,
		GenerationNiceness:  10,
		// A bounded default playback cache so composed-picture
		// renditions render without setup; LRU eviction keeps it under budget.
		PlaybackCacheBudgetBytes: DefaultPlaybackCacheBudgetBytes,
		EventsRetentionDays:      180,
		TrashEnabled:             true,
		AgentAccess:              "off",
		StallDiagnosis: StallDiagnosisConfig{
			Enabled:   true,
			Interval:  15 * time.Second,
			Retention: 6 * time.Hour,
		},
		PodcastAppleChart: true,
		JellyfinCompat: JellyfinCompatConfig{
			AllowedCIDRs: []string{"127.0.0.0/8", "::1/128"},
		},
		OIDC: OIDCConfig{
			ProviderName: "SSO",
			Scopes:       []string{"openid", "profile", "email"},
		},
	}
}

// Load resolves configuration from environment variables and command-line flags.
func Load(args []string, lookupEnv func(string) (string, bool)) (Config, error) {
	return LoadWithOutput(args, lookupEnv, io.Discard)
}

// LoadWithOutput resolves configuration and writes flag help to output.
func LoadWithOutput(args []string, lookupEnv func(string) (string, bool), output io.Writer) (Config, error) {
	cfg, err := Parse(args, lookupEnv, output)
	if err != nil {
		return Config{}, err
	}
	if err := cfg.PrepareDataDir(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Parse resolves configuration without creating any files or directories.
func Parse(args []string, lookupEnv func(string) (string, bool), output io.Writer) (Config, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if output == nil {
		output = io.Discard
	}

	cfg := Default()
	if value, ok := lookupEnv("BEAMFALL_ADDR"); ok && value != "" {
		cfg.Addr = value
	}
	if value, ok := lookupEnv("BEAMFALL_DATA_DIR"); ok && value != "" {
		cfg.DataDir = value
	}
	if value, ok := lookupEnv("BEAMFALL_SERVER_NAME"); ok && value != "" {
		cfg.ServerName = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_NODEHOST_LISTEN"); ok && value != "" {
		cfg.NodeHostListen = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_PUBLIC_METRICS"); ok && value != "" {
		publicMetrics, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_PUBLIC_METRICS: %w", err)
		}
		cfg.PublicMetrics = publicMetrics
	}
	if value, ok := lookupEnv("BEAMFALL_DISCOVERY_ENABLED"); ok && value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_DISCOVERY_ENABLED: %w", err)
		}
		cfg.Discovery.Enabled = enabled
	}
	if value, ok := lookupEnv("BEAMFALL_STREAM_TOKEN_KEY"); ok && value != "" {
		key, err := decodeKey(value)
		if err != nil {
			return Config{}, err
		}
		cfg.StreamTokenKey = key
	}
	if value, ok := lookupEnv("BEAMFALL_SEED_DEVELOPMENT_DATA"); ok && value != "" {
		seed, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_SEED_DEVELOPMENT_DATA: %w", err)
		}
		cfg.SeedDevelopmentData = seed
	}
	if value, ok := lookupEnv("BEAMFALL_SEED"); ok && value != "" {
		cfg.SeedProfile = value
	}
	// Parsed after BEAMFALL_SEED so the contract-named env wins when both are set
	// (the Apple harness names --seed-profile / BEAMFALL_SEED_PROFILE verbatim).
	if value, ok := lookupEnv("BEAMFALL_SEED_PROFILE"); ok && value != "" {
		cfg.SeedProfile = value
	}
	if value, ok := lookupEnv("BEAMFALL_REVIEW_DEMO_ENROLLMENT_ENABLED"); ok && value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_REVIEW_DEMO_ENROLLMENT_ENABLED: %w", err)
		}
		cfg.ReviewDemoEnrollment.Enabled = enabled
	}
	if value, ok := lookupEnv("BEAMFALL_REVIEW_DEMO_PROFILE_ID"); ok {
		cfg.ReviewDemoEnrollment.ProfileID = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_ALLOW_CONFORMANCE_SEED"); ok && value != "" {
		allow, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_ALLOW_CONFORMANCE_SEED: %w", err)
		}
		cfg.AllowConformanceSeed = allow
	}
	if value, ok := lookupEnv("BEAMFALL_ALLOW_TEST_SEED"); ok && value != "" {
		allow, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_ALLOW_TEST_SEED: %w", err)
		}
		cfg.AllowTestSeed = allow
	}
	if value, ok := lookupEnv("BEAMFALL_ALLOW_NETWORK_DATA_DIR"); ok && value != "" {
		allow, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_ALLOW_NETWORK_DATA_DIR: %w", err)
		}
		cfg.AllowNetworkDataDir = allow
	}
	if value, ok := lookupEnv("BEAMFALL_CORE_ONLY"); ok && value != "" {
		coreOnly, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_CORE_ONLY: %w", err)
		}
		cfg.CoreOnly = coreOnly
	}

	if value, ok := lookupEnv("BEAMFALL_HLS_ON_DEMAND"); ok && value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_HLS_ON_DEMAND: %w", err)
		}
		cfg.HLSOnDemand = enabled
	}
	if value, ok := lookupEnv("BEAMFALL_TRANSCODE_CAP"); ok && value != "" {
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 1 {
			return Config{}, fmt.Errorf("invalid BEAMFALL_TRANSCODE_CAP %q: must be a positive integer", value)
		}
		cfg.TranscodeCap = limit
		cfg.TranscodeCapExplicit = true
	}
	if value, ok := lookupEnv("BEAMFALL_TRANSCODE_TMP"); ok {
		cfg.TranscodeScratchDir = strings.TrimSpace(value)
		cfg.TranscodeScratchDirExplicit = cfg.TranscodeScratchDir != ""
	}
	for _, limit := range []struct {
		key string
		dst *uint64
	}{
		{"BEAMFALL_OFFLINE_PACK_GLOBAL_BYTES", &cfg.OfflinePackGlobalBytes},
		{"BEAMFALL_OFFLINE_PACK_PROFILE_BYTES", &cfg.OfflinePackProfileBytes},
		{"BEAMFALL_OFFLINE_PACK_DEVICE_BYTES", &cfg.OfflinePackDeviceBytes},
		{"BEAMFALL_OFFLINE_PACK_MIN_FREE_BYTES", &cfg.OfflinePackMinFreeBytes},
	} {
		if value, ok := lookupEnv(limit.key); ok && value != "" {
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				return Config{}, fmt.Errorf("invalid %s: must be a non-negative integer", limit.key)
			}
			*limit.dst = n
		}
	}
	if value, ok := lookupEnv("BEAMFALL_TRANSCODE_SCRATCH_MAX_BYTES"); ok && value != "" {
		limit, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_TRANSCODE_SCRATCH_MAX_BYTES %q: must be a non-negative integer", value)
		}
		cfg.TranscodeScratchMaxBytes = limit
	}
	if value, ok := lookupEnv("BEAMFALL_TRANSCODE_SCRATCH_HEADROOM_BYTES"); ok && value != "" {
		headroom, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_TRANSCODE_SCRATCH_HEADROOM_BYTES %q: must be a non-negative integer", value)
		}
		cfg.TranscodeScratchHeadroomBytes = headroom
	}
	if value, ok := lookupEnv("BEAMFALL_TRANSCODE_SEGMENT_STORE"); ok && value != "" {
		cfg.TranscodeSegmentStore = value
	}
	if value, ok := lookupEnv("BEAMFALL_TRANSCODE_MEMORY_MAX_BYTES"); ok && value != "" {
		limit, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_TRANSCODE_MEMORY_MAX_BYTES %q: must be a non-negative integer", value)
		}
		cfg.TranscodeMemoryMaxBytes = limit
	}
	if value, ok := lookupEnv("BEAMFALL_PREWARM_MODE"); ok {
		mode := strings.TrimSpace(strings.ToLower(value))
		if mode != "" {
			switch mode {
			case "off", "metadata", "transcode":
				cfg.PrewarmMode = mode
			default:
				return Config{}, fmt.Errorf("invalid BEAMFALL_PREWARM_MODE %q: must be one of off, metadata, transcode", value)
			}
		}
	}
	if value, ok := lookupEnv("BEAMFALL_LOG_LEVEL"); ok && value != "" {
		level, err := ParseLogLevel(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_LOG_LEVEL %q: %w", value, err)
		}
		cfg.LogLevel = level
	}
	if value, ok := lookupEnv("BEAMFALL_GENERATION_WORKERS"); ok && value != "" {
		workers, err := strconv.Atoi(value)
		if err != nil || workers < 1 {
			return Config{}, fmt.Errorf("invalid BEAMFALL_GENERATION_WORKERS %q: must be a positive integer", value)
		}
		cfg.GenerationWorkers = workers
	}
	if value, ok := lookupEnv("BEAMFALL_BACKGROUND_CPU_BUDGET"); ok && value != "" {
		budget, err := strconv.Atoi(value)
		if err != nil || budget < 1 {
			return Config{}, fmt.Errorf("invalid BEAMFALL_BACKGROUND_CPU_BUDGET %q: must be a positive integer", value)
		}
		cfg.BackgroundCPUBudget = budget
	}
	if value, ok := lookupEnv("BEAMFALL_GENERATION_NICENESS"); ok && value != "" {
		niceness, err := strconv.Atoi(value)
		if err != nil || niceness < 0 || niceness > 19 {
			return Config{}, fmt.Errorf("invalid BEAMFALL_GENERATION_NICENESS %q: must be 0..19", value)
		}
		cfg.GenerationNiceness = niceness
	}
	if value, ok := lookupEnv("BEAMFALL_PLAYBACK_CACHE_BUDGET_BYTES"); ok && value != "" {
		budget, err := strconv.ParseInt(value, 10, 64)
		if err != nil || budget < 0 {
			return Config{}, fmt.Errorf("invalid BEAMFALL_PLAYBACK_CACHE_BUDGET_BYTES %q: must be a non-negative integer", value)
		}
		cfg.PlaybackCacheBudgetBytes = budget
		cfg.PlaybackCacheBudgetExplicit = true
	}
	if value, ok := lookupEnv("BEAMFALL_HOT_SEGMENT_CACHE_BYTES"); ok && value != "" {
		bytes, err := strconv.ParseInt(value, 10, 64)
		if err != nil || bytes < 0 {
			return Config{}, fmt.Errorf("invalid BEAMFALL_HOT_SEGMENT_CACHE_BYTES %q: must be a non-negative integer", value)
		}
		cfg.HotSegmentCacheBytes = bytes
	}
	if value, ok := lookupEnv("BEAMFALL_TRASH_ENABLED"); ok && value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_TRASH_ENABLED: %w", err)
		}
		cfg.TrashEnabled = enabled
	}
	if value, ok := lookupEnv("BEAMFALL_AGENT_ACCESS"); ok && value != "" {
		cfg.AgentAccess = value
	}
	if value, ok := lookupEnv("BEAMFALL_AGENT_ALLOW_PROFILES"); ok && value != "" {
		allow, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_AGENT_ALLOW_PROFILES: %w", err)
		}
		cfg.AgentAllowProfiles = allow
	}
	if err := parseStallDiagnosis(&cfg.StallDiagnosis, lookupEnv); err != nil {
		return Config{}, err
	}
	if value, ok := lookupEnv("BEAMFALL_PUSH_REGISTRATION_ENABLED"); ok && value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_PUSH_REGISTRATION_ENABLED: %w", err)
		}
		cfg.PushRegistrationEnabled = enabled
	}
	if value, ok := lookupEnv("BEAMFALL_JELLYFIN_COMPAT_ENABLED"); ok && value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_JELLYFIN_COMPAT_ENABLED: %w", err)
		}
		cfg.JellyfinCompat.Enabled = enabled
	}
	if value, ok := lookupEnv("BEAMFALL_JELLYFIN_COMPAT_CIDRS"); ok {
		cfg.JellyfinCompat.AllowedCIDRs = parseList(value)
	}
	if value, ok := lookupEnv("BEAMFALL_JELLYFIN_COMPAT_TRUSTED_PROXIES"); ok {
		cfg.JellyfinCompat.TrustedProxyCIDRs = parseList(value)
	}
	if value, ok := lookupEnv("BEAMFALL_OIDC_ENABLED"); ok {
		enabled, err := strconv.ParseBool(strings.TrimSpace(value))
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_OIDC_ENABLED: %w", err)
		}
		cfg.OIDC.Enabled = enabled
	}
	if value, ok := lookupEnv("BEAMFALL_OIDC_PROVIDER_NAME"); ok {
		cfg.OIDC.ProviderName = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_OIDC_ISSUER"); ok {
		cfg.OIDC.Issuer = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_OIDC_CLIENT_ID"); ok {
		cfg.OIDC.ClientID = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_OIDC_CLIENT_SECRET"); ok {
		cfg.OIDC.ClientSecret = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_OIDC_REDIRECT_URL"); ok {
		cfg.OIDC.RedirectURL = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_OIDC_SCOPES"); ok {
		cfg.OIDC.Scopes = parseList(value)
	}
	if value, ok := lookupEnv("BEAMFALL_OIDC_ALLOW_INSECURE_LOOPBACK"); ok {
		allowLoopback, err := strconv.ParseBool(strings.TrimSpace(value))
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_OIDC_ALLOW_INSECURE_LOOPBACK: %w", err)
		}
		cfg.OIDC.AllowInsecureLoopback = allowLoopback
	}
	if value, ok := lookupEnv("BEAMFALL_SUBTITLE_SEARCH_PROVIDERS"); ok {
		cfg.SubtitleSearchProviders = parseList(value)
	}
	if value, ok := lookupEnv("BEAMFALL_QBITTORRENT_URL"); ok {
		cfg.QBittorrentURL = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_QBITTORRENT_USERNAME"); ok {
		cfg.QBittorrentUsername = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_QBITTORRENT_ROUTING"); ok {
		routing, err := parseRouting(value)
		if err != nil {
			return Config{}, err
		}
		cfg.QBittorrentRouting = routing
	}
	if value, ok := lookupEnv("BEAMFALL_PODCAST_APPLE_CHART"); ok && value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_PODCAST_APPLE_CHART: %w", err)
		}
		cfg.PodcastAppleChart = enabled
	}
	if value, ok := lookupEnv("BEAMFALL_PUBLIC_DOMAIN"); ok {
		cfg.RemoteAccess.DirectHTTPS.PublicDomain = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_ACME_TERMS_ACCEPTED"); ok && value != "" {
		accepted, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BEAMFALL_ACME_TERMS_ACCEPTED: %w", err)
		}
		cfg.RemoteAccess.DirectHTTPS.ACMETermsAccepted = accepted
	}
	if value, ok := lookupEnv("BEAMFALL_ACME_CACHE_DIR"); ok {
		cfg.RemoteAccess.DirectHTTPS.ACMECacheDir = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_RELAY_ENDPOINT"); ok {
		cfg.RemoteAccess.Relay.Endpoint = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_RELAY_PUBLIC_HOST"); ok {
		cfg.RemoteAccess.Relay.PublicHost = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_RELAY_TLS_BUNDLE"); ok {
		cfg.RemoteAccess.Relay.TLSBundle = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_RELAY_CA"); ok {
		cfg.RemoteAccess.Relay.CAFile = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_RELAY_TRANSPORT"); ok {
		cfg.RemoteAccess.Relay.Transport = strings.TrimSpace(value)
	}
	if value, ok := lookupEnv("BEAMFALL_RELAY_YAMUX_STREAM_WINDOW_BYTES"); ok {
		window, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return Config{}, fmt.Errorf("parse BEAMFALL_RELAY_YAMUX_STREAM_WINDOW_BYTES: %w", err)
		}
		cfg.RemoteAccess.Relay.YamuxStreamWindowBytes = window
	}

	fs := flag.NewFlagSet("beamfall serve", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.StringVar(&cfg.Addr, "addr", cfg.Addr, "listen address")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "data directory")
	fs.StringVar(&cfg.ServerName, "server-name", cfg.ServerName, "server name advertised to clients")
	fs.BoolVar(&cfg.PublicMetrics, "public-metrics", cfg.PublicMetrics, "serve /metrics to any caller with no scrape credential (default false)")
	fs.BoolVar(&cfg.Discovery.Enabled, "discovery-enabled", cfg.Discovery.Enabled, "advertise this server with Bonjour/mDNS")
	fs.BoolVar(&cfg.SeedDevelopmentData, "seed-development-data", cfg.SeedDevelopmentData, "seed deterministic development catalog and credentials")
	fs.StringVar(&cfg.SeedProfile, "seed-profile", cfg.SeedProfile, "seed profile: development, demo, conformance, or acceptance (conformance/acceptance are test/dev-only)")
	fs.StringVar(&cfg.SeedProfile, "seed", cfg.SeedProfile, "back-compat alias for --seed-profile")
	fs.BoolVar(&cfg.ReviewDemoEnrollment.Enabled, "review-demo-enrollment-enabled", cfg.ReviewDemoEnrollment.Enabled, "enable App Review demo enrollment key from <data-dir>/secrets/review-demo-enrollment-key")
	fs.StringVar(&cfg.ReviewDemoEnrollment.ProfileID, "review-demo-profile-id", cfg.ReviewDemoEnrollment.ProfileID, "Profile ID used for App Review demo enrollment")
	fs.BoolVar(&cfg.AllowConformanceSeed, "allow-conformance-seed", cfg.AllowConformanceSeed, "permit the test/dev-only conformance seed profile")
	fs.BoolVar(&cfg.AllowTestSeed, "allow-test-seed", cfg.AllowTestSeed, "permit the test/dev-only acceptance seed profile and --seed-development-data (plants known credentials; never a production serve)")
	fs.BoolVar(&cfg.AllowNetworkDataDir, "allow-network-data-dir", cfg.AllowNetworkDataDir, "allow SQLite data directory on a network filesystem")
	fs.BoolVar(&cfg.CoreOnly, "core-only", cfg.CoreOnly, "disable compiled first-party plugin bundles and hooks (load dynamic addons only)")
	fs.BoolVar(&cfg.HLSOnDemand, "hls-on-demand", cfg.HLSOnDemand, "encode only the requested HLS quality to save CPU (uncached quality switches may restart FFmpeg)")
	fs.IntVar(&cfg.TranscodeCap, "transcode-cap", cfg.TranscodeCap, "maximum concurrent transcode sessions")
	fs.IntVar(&cfg.ProcessCap, "process-cap", cfg.ProcessCap, "maximum concurrent FFmpeg playback processes, copied-video and audio-only included (0 = unbounded)")
	fs.IntVar(&cfg.EgressBudgetKbps, "egress-budget-kbps", cfg.EgressBudgetKbps, "playback egress budget in kbit/s; sessions may reserve 80% of it (0 = unbounded)")
	fs.IntVar(&cfg.StorageReadBudgetKbps, "storage-read-budget-kbps", cfg.StorageReadBudgetKbps, "source-storage read budget in kbit/s for playback reservations (0 = unbounded)")
	fs.StringVar(&cfg.TranscodeScratchDir, "transcode-tmp", cfg.TranscodeScratchDir, "existing scratch directory for live HLS transcodes (empty = <data-dir>/transcode)")
	fs.Uint64Var(&cfg.TranscodeScratchMaxBytes, "transcode-scratch-max-bytes", cfg.TranscodeScratchMaxBytes, "maximum concurrent live-HLS scratch reservations in bytes (0 = free-space headroom only)")
	fs.Uint64Var(&cfg.TranscodeScratchHeadroomBytes, "transcode-scratch-headroom-bytes", cfg.TranscodeScratchHeadroomBytes, "free scratch bytes live HLS must preserve (0 = max(5 GiB, 10%))")
	fs.StringVar(&cfg.TranscodeSegmentStore, "transcode-segment-store", cfg.TranscodeSegmentStore, "where live HLS segments are held: auto, memory or disk (auto = memory when enough is available)")
	fs.Uint64Var(&cfg.TranscodeMemoryMaxBytes, "transcode-memory-max-bytes", cfg.TranscodeMemoryMaxBytes, "maximum bytes of live HLS segments held in memory (0 = min(2 GiB, 1/8 of available memory))")
	fs.TextVar(&cfg.LogLevel, "log-level", &cfg.LogLevel, "operator log level: debug, info, warn, or error")
	fs.IntVar(&cfg.GenerationWorkers, "generation-workers", cfg.GenerationWorkers, "background generation worker-pool size (low-power default 1)")
	fs.IntVar(&cfg.BackgroundCPUBudget, "background-cpu-budget", cfg.BackgroundCPUBudget, "concurrent background generation slot budget (low-power default 1)")
	fs.IntVar(&cfg.GenerationNiceness, "generation-niceness", cfg.GenerationNiceness, "Unix niceness 0..19 for background FFmpeg generation on Linux (low-power default 10)")
	fs.Int64Var(&cfg.PlaybackCacheBudgetBytes, "playback-cache-budget-bytes", cfg.PlaybackCacheBudgetBytes, "disk budget for the precomputed playback rendition cache in bytes (default 20 GiB; 0 disables the cache, ADR-0057)")
	fs.Int64Var(&cfg.HotSegmentCacheBytes, "hot-segment-cache-bytes", cfg.HotSegmentCacheBytes, "RAM budget for the hot HLS segment fan-out cache in bytes (0 keeps segments disk-served, ADR-0057)")
	fs.BoolVar(&cfg.TrashEnabled, "trash-enabled", cfg.TrashEnabled, "server-side trash (disabling skips autonomous deletion; restart required)")
	fs.StringVar(&cfg.AgentAccess, "agent-access", cfg.AgentAccess, "admin API token tiers the server accepts: off (cli tokens only; default), diagnostics or agent (CORE-4044)")
	fs.BoolVar(&cfg.AgentAllowProfiles, "agent-allow-profiles", cfg.AgentAllowProfiles, "let diagnosticsBundle carry runtime profiles (heap, goroutine stacks); off by default")
	fs.BoolVar(&cfg.PushRegistrationEnabled, "push-registration-enabled", cfg.PushRegistrationEnabled, "accept device push tokens and enable configured push transports (ADR-0039)")
	fs.BoolVar(&cfg.JellyfinCompat.Enabled, "jellyfin-compat-enabled", cfg.JellyfinCompat.Enabled, "enable the local Jellyfin API compatibility route group")
	var jellyfinCompatCIDRsFlag string
	var jellyfinCompatTrustedProxiesFlag string
	fs.StringVar(&jellyfinCompatCIDRsFlag, "jellyfin-compat-cidrs", "", "comma-separated client CIDRs allowed to reach compatibility routes")
	fs.StringVar(&jellyfinCompatTrustedProxiesFlag, "jellyfin-compat-trusted-proxies", "", "comma-separated reverse-proxy CIDRs whose single X-Forwarded-For hop is trusted")
	fs.BoolVar(&cfg.OIDC.Enabled, "oidc-enabled", cfg.OIDC.Enabled, "enable OpenID Connect Single Sign-On for web sign-in")
	fs.StringVar(&cfg.OIDC.ProviderName, "oidc-provider-name", cfg.OIDC.ProviderName, "display label for the configured OIDC provider")
	fs.StringVar(&cfg.OIDC.Issuer, "oidc-issuer", cfg.OIDC.Issuer, "OIDC provider issuer base URL (must use https unless -oidc-allow-insecure-loopback is set)")
	fs.StringVar(&cfg.OIDC.ClientID, "oidc-client-id", cfg.OIDC.ClientID, "OIDC client identifier")
	fs.StringVar(&cfg.OIDC.ClientSecret, "oidc-client-secret", cfg.OIDC.ClientSecret, "optional OIDC client secret for confidential clients")
	fs.StringVar(&cfg.OIDC.RedirectURL, "oidc-redirect-url", cfg.OIDC.RedirectURL, "OIDC callback URL registered with the provider")
	var oidcScopesFlag string
	fs.StringVar(&oidcScopesFlag, "oidc-scopes", "", "comma-separated OIDC scopes (default openid,profile,email)")
	fs.BoolVar(&cfg.OIDC.AllowInsecureLoopback, "oidc-allow-insecure-loopback", cfg.OIDC.AllowInsecureLoopback, "allow plain http OIDC issuer and redirect URLs on loopback hosts for local testing")
	var subtitleSearchProvidersFlag string
	fs.StringVar(&subtitleSearchProvidersFlag, "subtitle-search-providers", "", "comma-separated online subtitle providers to enable (opensubtitles); empty disables online subtitle search")
	fs.StringVar(&cfg.QBittorrentURL, "qbittorrent-url", cfg.QBittorrentURL, "qBittorrent Web API base URL (empty disables ingest)")
	fs.StringVar(&cfg.QBittorrentUsername, "qbittorrent-username", cfg.QBittorrentUsername, "qBittorrent Web API username (password lives in the secure store)")
	var routingFlag string
	fs.StringVar(&routingFlag, "qbittorrent-routing", "", qbittorrentRoutingHelp)
	fs.StringVar(&cfg.RemoteAccess.DirectHTTPS.PublicDomain, "public-domain", cfg.RemoteAccess.DirectHTTPS.PublicDomain, "public FQDN to obtain an ACME TLS cert for (empty = LAN-only HTTP)")
	fs.BoolVar(&cfg.RemoteAccess.DirectHTTPS.ACMETermsAccepted, "acme-terms-accepted", cfg.RemoteAccess.DirectHTTPS.ACMETermsAccepted, "accept the ACME CA Terms of Service (required before any cert is issued)")
	fs.StringVar(&cfg.RemoteAccess.DirectHTTPS.ACMECacheDir, "acme-cache-dir", cfg.RemoteAccess.DirectHTTPS.ACMECacheDir, "directory for autocert's cert/account cache (empty = <data-dir>/acme)")
	fs.StringVar(&cfg.RemoteAccess.Relay.Endpoint, "relay-endpoint", cfg.RemoteAccess.Relay.Endpoint, "self-hosted relay carrier address to dial out to (empty = the connection saved by `beamfall relay connect`, if any)")
	fs.StringVar(&cfg.RemoteAccess.Relay.PublicHost, "relay-public-host", cfg.RemoteAccess.Relay.PublicHost, "SNI host the relay routes inbound connections by (empty = public-domain)")
	fs.StringVar(&cfg.RemoteAccess.Relay.TLSBundle, "relay-tls-bundle", cfg.RemoteAccess.Relay.TLSBundle, "relay-only fullchain PEM for this server's pinned public key (certificates only, reloads on handshake)")
	fs.StringVar(&cfg.RemoteAccess.Relay.CAFile, "relay-ca", cfg.RemoteAccess.Relay.CAFile, "relay carrier CA PEM file (empty = system roots)")
	fs.StringVar(&cfg.RemoteAccess.Relay.Transport, "relay-transport", cfg.RemoteAccess.Relay.Transport, "relay carrier transport: auto (QUIC, falling back to TLS/TCP when UDP does not reach the relay), tcp or quic (default auto)")
	fs.IntVar(&cfg.RemoteAccess.Relay.YamuxStreamWindowBytes, "relay-yamux-stream-window-bytes", cfg.RemoteAccess.Relay.YamuxStreamWindowBytes, "tcp relay carrier per-stream window in bytes; 0 uses the 4 MiB default; match the relay's --yamux-stream-window-bytes")
	attached := cfg.Role == serverrole.Attached
	fs.BoolVar(&attached, "attached", attached, "run as an attached Origin Node (ADR-0123): performs byte-local work but never authors catalog rows, issues Stream Tokens, or authors engagement (default: main server)")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "transcode-cap":
			cfg.TranscodeCapExplicit = true
		case "playback-cache-budget-bytes":
			cfg.PlaybackCacheBudgetExplicit = true
		case "transcode-tmp":
			cfg.TranscodeScratchDirExplicit = strings.TrimSpace(cfg.TranscodeScratchDir) != ""
		case "subtitle-search-providers":
			// An explicit empty flag turns off what the environment enabled.
			cfg.SubtitleSearchProviders = parseList(subtitleSearchProvidersFlag)
		}
	})
	if attached {
		cfg.Role = serverrole.Attached
	} else {
		cfg.Role = serverrole.Main
	}
	if routingFlag != "" {
		routing, err := parseRouting(routingFlag)
		if err != nil {
			return Config{}, err
		}
		cfg.QBittorrentRouting = routing
	}
	if jellyfinCompatCIDRsFlag != "" {
		cfg.JellyfinCompat.AllowedCIDRs = parseList(jellyfinCompatCIDRsFlag)
	}
	if jellyfinCompatTrustedProxiesFlag != "" {
		cfg.JellyfinCompat.TrustedProxyCIDRs = parseList(jellyfinCompatTrustedProxiesFlag)
	}
	if oidcScopesFlag != "" {
		cfg.OIDC.Scopes = parseList(oidcScopesFlag)
	}
	if fs.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	cfg, err := validate(cfg)
	if err != nil {
		return Config{}, err
	}
	cfg.RemoteAccess = cfg.RemoteAccess.normalize(cfg.DataDir)
	// Without an endpoint, PrepareDataDir checks again after it has looked for
	// a saved relay connection.
	if cfg.RemoteAccess.Relay.Endpoint != "" {
		if err := cfg.RemoteAccess.Relay.validateTLSBundle(); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

// PrepareDataDir checks the explicit scratch directory, applies a saved relay
// connection, and loads or creates the stream token key. Serve calls it while
// holding the final directory lock.
func (cfg *Config) PrepareDataDir() error {
	if err := cfg.useSavedRelay(); err != nil {
		return err
	}
	if cfg.TranscodeScratchDirExplicit {
		if err := ValidateTranscodeScratchDir(cfg.TranscodeScratchDir); err != nil {
			return err
		}
	}
	if len(cfg.StreamTokenKey) != 0 {
		return nil
	}
	key, err := loadOrCreateStreamTokenKey(cfg.DataDir)
	if err != nil {
		return err
	}
	cfg.StreamTokenKey = key
	return nil
}

// normalize resolves the relative defaults that depend on DataDir: the ACME
// cache directory falls back to <DataDir>/acme, and the relay's routed public
// host falls back to the direct-HTTPS PublicDomain when not set explicitly
// (the common single-domain case). Both are pure derivations — no I/O, no
// secret access.
func (r RemoteAccessConfig) normalize(dataDir string) RemoteAccessConfig {
	if r.DirectHTTPS.PublicDomain != "" && r.DirectHTTPS.ACMECacheDir == "" {
		r.DirectHTTPS.ACMECacheDir = filepath.Join(dataDir, "acme")
	}
	if r.Relay.Endpoint != "" && r.Relay.PublicHost == "" {
		r.Relay.PublicHost = r.DirectHTTPS.PublicDomain
	}
	return r
}

// DirectHTTPSEnabled reports whether the direct-HTTPS + ACME path is active: a
// public domain set AND the ACME terms accepted. A domain without accepted
// terms is honestly NOT enabled — autocert would refuse to register, so the
// server stays on plain HTTP and the Console shows the gate.
func (r RemoteAccessConfig) DirectHTTPSEnabled() bool {
	return r.DirectHTTPS.PublicDomain != "" && r.DirectHTTPS.ACMETermsAccepted
}

// RelayConfigured reports whether the relay carrier path has an endpoint set.
// It does NOT assert the token secret exists — that is resolved (and may fail)
// at dial time, so a missing secret surfaces as an honest connection error
// rather than hiding the configured intent.
func (r RemoteAccessConfig) RelayConfigured() bool {
	return r.Relay.Endpoint != ""
}

// SubtitleProviderOpenSubtitles names the OpenSubtitles REST provider.
const SubtitleProviderOpenSubtitles = "opensubtitles"

var (
	subtitleProvidersMu         sync.RWMutex
	registeredSubtitleProviders = map[string]bool{
		SubtitleProviderOpenSubtitles: true,
	}
)

// RegisterSubtitleProvider adds a lowercase subtitle provider slug to the
// set accepted by bootstrap configuration validation.
func RegisterSubtitleProvider(id string) error {
	trimmed := strings.TrimSpace(id)
	if !validSubtitleProviderSlug(trimmed) {
		return fmt.Errorf("invalid subtitle search provider %q", id)
	}
	subtitleProvidersMu.Lock()
	defer subtitleProvidersMu.Unlock()
	registeredSubtitleProviders[trimmed] = true
	return nil
}

// SubtitleSearchProviderRegistered reports whether id is registered for bootstrap
// subtitle search configuration.
func SubtitleSearchProviderRegistered(id string) bool {
	subtitleProvidersMu.RLock()
	defer subtitleProvidersMu.RUnlock()
	return registeredSubtitleProviders[id]
}

func supportedSubtitleProviders() string {
	subtitleProvidersMu.RLock()
	out := make([]string, 0, len(registeredSubtitleProviders))
	for id := range registeredSubtitleProviders {
		out = append(out, id)
	}
	subtitleProvidersMu.RUnlock()
	slices.Sort(out)
	return strings.Join(out, ", ")
}

func validSubtitleProviderSlug(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			continue
		}
		if i > 0 && c == '-' {
			continue
		}
		return false
	}
	return true
}

func validate(cfg Config) (Config, error) {
	switch access := strings.ToLower(strings.TrimSpace(cfg.AgentAccess)); access {
	case "", "off":
		cfg.AgentAccess = "off"
	case "diagnostics", "agent":
		cfg.AgentAccess = access
	default:
		return Config{}, fmt.Errorf("invalid agent access %q: use off, diagnostics or agent (BEAMFALL_AGENT_ACCESS or --agent-access)", cfg.AgentAccess)
	}
	if cfg.Addr == "" {
		return Config{}, errors.New("addr is required")
	}
	if _, _, err := net.SplitHostPort(cfg.Addr); err != nil {
		return Config{}, fmt.Errorf("invalid addr %q: %w", cfg.Addr, err)
	}
	cfg.ServerName = strings.TrimSpace(cfg.ServerName)
	if cfg.ServerName == "" {
		return Config{}, errors.New("server-name is required")
	}
	if cfg.DataDir == "" {
		return Config{}, errors.New("data-dir is required")
	}
	absDataDir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return Config{}, fmt.Errorf("resolve data-dir %q: %w", cfg.DataDir, err)
	}
	cfg.DataDir = absDataDir
	if cfg.TranscodeCap < 1 {
		return Config{}, errors.New("transcode-cap must be at least 1")
	}
	switch cfg.TranscodeSegmentStore = strings.ToLower(strings.TrimSpace(cfg.TranscodeSegmentStore)); cfg.TranscodeSegmentStore {
	case "":
		cfg.TranscodeSegmentStore = "auto"
	case "auto", "memory", "disk":
	default:
		return Config{}, fmt.Errorf("invalid transcode-segment-store %q: must be auto, memory or disk", cfg.TranscodeSegmentStore)
	}
	cfg.TranscodeScratchDir = strings.TrimSpace(cfg.TranscodeScratchDir)
	if cfg.TranscodeScratchDir != "" {
		// Resolve a relative path to its physical directory before validating
		// it, and keep that resolved path. Abs and Clean are lexical, so
		// "alias/.." under a symlink would collapse to a different directory,
		// and keeping the alias would let a retargeted symlink redirect the
		// startup sweep of session-* entries. Absolute paths stay verbatim.
		if !filepath.IsAbs(cfg.TranscodeScratchDir) {
			wd, err := os.Getwd()
			if err != nil {
				return Config{}, fmt.Errorf("resolve transcode-tmp %q: %w", cfg.TranscodeScratchDir, err)
			}
			resolved, err := filepath.EvalSymlinks(wd + string(filepath.Separator) + cfg.TranscodeScratchDir)
			if err != nil {
				return Config{}, fmt.Errorf("invalid transcode scratch dir %q: %w", cfg.TranscodeScratchDir, err)
			}
			cfg.TranscodeScratchDir = resolved
		}
	} else {
		cfg.TranscodeScratchDir = filepath.Join(cfg.DataDir, "transcode")
	}
	if cfg.GenerationWorkers < 1 {
		return Config{}, errors.New("generation-workers must be at least 1")
	}
	if cfg.BackgroundCPUBudget < 1 {
		return Config{}, errors.New("background-cpu-budget must be at least 1")
	}
	if cfg.GenerationNiceness < 0 || cfg.GenerationNiceness > 19 {
		return Config{}, errors.New("generation-niceness must be between 0 and 19")
	}
	if cfg.PlaybackCacheBudgetBytes < 0 {
		return Config{}, errors.New("playback-cache-budget-bytes must be non-negative")
	}
	if cfg.HotSegmentCacheBytes < 0 {
		return Config{}, errors.New("hot-segment-cache-bytes must be non-negative")
	}
	for _, cidr := range append(append([]string(nil), cfg.JellyfinCompat.AllowedCIDRs...), cfg.JellyfinCompat.TrustedProxyCIDRs...) {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			return Config{}, fmt.Errorf("invalid jellyfin compatibility CIDR %q: %w", cidr, err)
		}
	}
	for _, provider := range cfg.SubtitleSearchProviders {
		if !SubtitleSearchProviderRegistered(provider) {
			return Config{}, fmt.Errorf("unknown subtitle search provider %q (supported: %s)", provider, supportedSubtitleProviders())
		}
	}
	if cfg.JellyfinCompat.Enabled && len(cfg.JellyfinCompat.AllowedCIDRs) == 0 {
		return Config{}, errors.New("jellyfin compatibility mode requires at least one allowed CIDR")
	}
	cfg.OIDC.ProviderName = strings.TrimSpace(cfg.OIDC.ProviderName)
	if cfg.OIDC.ProviderName == "" {
		cfg.OIDC.ProviderName = "SSO"
	}
	cfg.OIDC.Issuer = strings.TrimSpace(cfg.OIDC.Issuer)
	cfg.OIDC.ClientID = strings.TrimSpace(cfg.OIDC.ClientID)
	cfg.OIDC.ClientSecret = strings.TrimSpace(cfg.OIDC.ClientSecret)
	cfg.OIDC.RedirectURL = strings.TrimSpace(cfg.OIDC.RedirectURL)
	var cleanScopes []string
	for _, s := range cfg.OIDC.Scopes {
		s = strings.TrimSpace(s)
		if s != "" {
			cleanScopes = append(cleanScopes, s)
		}
	}
	if len(cleanScopes) == 0 {
		cleanScopes = []string{"openid", "profile", "email"}
	}
	cfg.OIDC.Scopes = cleanScopes
	if cfg.OIDC.Enabled {
		if cfg.OIDC.Issuer == "" {
			return Config{}, errors.New("oidc-issuer is required when OIDC is enabled")
		}
		if cfg.OIDC.ClientID == "" {
			return Config{}, errors.New("oidc-client-id is required when OIDC is enabled")
		}
		if cfg.OIDC.RedirectURL == "" {
			return Config{}, errors.New("oidc-redirect-url is required when OIDC is enabled")
		}
		if err := validateOIDCEndpointURL("oidc-issuer", cfg.OIDC.Issuer, cfg.OIDC.AllowInsecureLoopback); err != nil {
			return Config{}, err
		}
		if err := validateOIDCEndpointURL("oidc-redirect-url", cfg.OIDC.RedirectURL, cfg.OIDC.AllowInsecureLoopback); err != nil {
			return Config{}, err
		}
	}
	cfg.RemoteAccess.DirectHTTPS.PublicDomain = strings.TrimSpace(cfg.RemoteAccess.DirectHTTPS.PublicDomain)
	cfg.RemoteAccess.DirectHTTPS.ACMECacheDir = strings.TrimSpace(cfg.RemoteAccess.DirectHTTPS.ACMECacheDir)
	cfg.RemoteAccess.Relay.Endpoint = strings.TrimSpace(cfg.RemoteAccess.Relay.Endpoint)
	cfg.RemoteAccess.Relay.PublicHost = strings.TrimSpace(cfg.RemoteAccess.Relay.PublicHost)
	cfg.RemoteAccess.Relay.TLSBundle = strings.TrimSpace(cfg.RemoteAccess.Relay.TLSBundle)
	cfg.RemoteAccess.Relay.CAFile = strings.TrimSpace(cfg.RemoteAccess.Relay.CAFile)
	cfg.RemoteAccess.Relay.Transport = strings.TrimSpace(cfg.RemoteAccess.Relay.Transport)
	switch cfg.RemoteAccess.Relay.Transport {
	case "":
		cfg.RemoteAccess.Relay.Transport = RelayTransportAuto
	case RelayTransportAuto, RelayTransportTCP, RelayTransportQUIC:
	default:
		return Config{}, fmt.Errorf("unknown relay transport %q (want %q, %q or %q)", cfg.RemoteAccess.Relay.Transport, RelayTransportAuto, RelayTransportTCP, RelayTransportQUIC)
	}
	if window := cfg.RemoteAccess.Relay.YamuxStreamWindowBytes; window < 0 || (window > 0 && window < MinRelayYamuxStreamWindowBytes) || int64(window) > math.MaxUint32 {
		return Config{}, fmt.Errorf("relay yamux stream window %d bytes: want 0 (default) or %d to %d", window, MinRelayYamuxStreamWindowBytes, uint64(math.MaxUint32))
	}
	cfg.ReviewDemoEnrollment.ProfileID = strings.TrimSpace(cfg.ReviewDemoEnrollment.ProfileID)
	if cfg.ReviewDemoEnrollment.Enabled && cfg.ReviewDemoEnrollment.ProfileID == "" {
		cfg.ReviewDemoEnrollment.ProfileID = "profile-demo-default"
	}
	// --seed-development-data plants known dev credentials, so it is test/dev-only
	// and hard-refuses under a production config (AllowTestSeed unset). This is a
	// separate boolean field from the named seed profile, so it must be guarded
	// before the SeedProfile switch (cfg.SeedProfile is "" when only this is set).
	if cfg.SeedDevelopmentData && !cfg.AllowTestSeed {
		return Config{}, errors.New("--seed-development-data is test/dev-only: set --allow-test-seed or BEAMFALL_ALLOW_TEST_SEED=1")
	}
	switch cfg.SeedProfile {
	case "", "development", "demo":
	case "conformance":
		// Test/dev-only: the conformance seed boots a deterministic, publicly
		// known world (fixed clock + fixed Stream-Token key) and must never be
		// reachable from a normal production serve.
		if !cfg.AllowConformanceSeed {
			return Config{}, errors.New("seed profile \"conformance\" is test/dev-only: set --allow-conformance-seed or BEAMFALL_ALLOW_CONFORMANCE_SEED=1")
		}
	case "acceptance":
		// Test/dev-only: the acceptance seed plants publicly known PIN/secret/
		// admin-password credentials (the Apple e2e fixture world) and must never
		// be reachable from a normal production serve.
		if !cfg.AllowTestSeed {
			return Config{}, errors.New("seed profile \"acceptance\" is test/dev-only: set --allow-test-seed or BEAMFALL_ALLOW_TEST_SEED=1")
		}
	default:
		return Config{}, fmt.Errorf("unknown seed profile %q", cfg.SeedProfile)
	}
	return cfg, nil
}

// ParseLogLevel parses a log level name (debug, info, warn, error, in any case
// and with surrounding space, or an offset such as info+2).
func ParseLogLevel(value string) (slog.Level, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToUpper(strings.TrimSpace(value)))); err != nil {
		return 0, err
	}
	return level, nil
}

// ValidateTranscodeScratchDir proves dir is an existing, writable directory by
// creating and removing a probe file in it. The Console temp-directory setting
// and the env/flag override share this one check.
func ValidateTranscodeScratchDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("invalid transcode scratch dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("invalid transcode scratch dir %q: not a directory", dir)
	}
	probe, err := os.CreateTemp(dir, ".beamfall-write-test-*")
	if err != nil {
		return fmt.Errorf("invalid transcode scratch dir %q: not writable: %w", dir, err)
	}
	name := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("invalid transcode scratch dir %q: write test failed: %w", dir, err)
	}
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("invalid transcode scratch dir %q: write test cleanup failed: %w", dir, err)
	}
	return nil
}

func loadOrCreateStreamTokenKey(dataDir string) ([]byte, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dataDir, "stream-token.key")
	if key, err := readStreamTokenKey(path); !errors.Is(err, os.ErrNotExist) {
		return key, err
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	won, err := publishStreamTokenKey(dataDir, path, base64.RawStdEncoding.EncodeToString(key)+"\n")
	if err != nil {
		return nil, err
	}
	if !won {
		// Another first boot published first: its key is the durable one,
		// so every process converges on it rather than on its own draft.
		return readStreamTokenKey(path)
	}
	return key, nil
}

// readStreamTokenKey reads and decodes a published key, refusing one whose
// mode is wider than owner read/write.
func readStreamTokenKey(path string) ([]byte, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path is the stream key inside the operator-configured data dir
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("%s must be mode 0600", path)
	}
	return decodeKey(string(data))
}

// publishStreamTokenKey makes encoded the durable key at path only if no key
// is there yet. The bytes are written and synced to a private temporary file,
// then hard-linked into place: the link either creates path with the whole
// key or fails because a concurrent first boot already did, so no reader ever
// sees a partial key and two boots can never end on different keys
// (CORE-0699). It reports whether this call's key won.
func publishStreamTokenKey(dataDir, path, encoded string) (bool, error) {
	tmp, err := os.CreateTemp(dataDir, ".stream-token.key.*")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if _, err := tmp.WriteString(encoded); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Link(tmpPath, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, err
	}
	syncDir(dataDir)
	return true, nil
}

// syncDir makes a new directory entry durable where the platform allows it.
// Best effort: Windows cannot open a directory for sync, and the key file
// itself is already synced.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil { // #nosec G304 -- dir is the operator-configured data dir
		_ = d.Sync()
		_ = d.Close()
	}
}

// parseRouting parses a "category=library,category2=library2" string into a
// category->Library map. Whitespace around tokens is trimmed; a
// malformed pair, an empty category, or an empty Library is a hard error rather
// than a silent drop — a missing route must be visible, never guessed.
func parseRouting(value string) (map[string]string, error) {
	routing := map[string]string{}
	for _, pair := range strings.Split(value, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		category, library, ok := strings.Cut(pair, "=")
		category = strings.TrimSpace(category)
		library = strings.TrimSpace(library)
		if !ok || category == "" || library == "" {
			return nil, fmt.Errorf("invalid qbittorrent routing entry %q: expected category=library", pair)
		}
		if existing, dup := routing[category]; dup && existing != library {
			return nil, fmt.Errorf("conflicting qbittorrent routing for category %q", category)
		}
		routing[category] = library
	}
	if len(routing) == 0 {
		return nil, nil
	}
	return routing, nil
}

func parseList(value string) []string {
	var out []string
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func decodeKey(value string) ([]byte, error) {
	key, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return nil, fmt.Errorf("invalid stream token key: %w", err)
	}
	if len(key) < 32 {
		return nil, errors.New("stream token key must be at least 32 bytes")
	}
	return key, nil
}

func validateOIDCEndpointURL(name, rawURL string, allowInsecureLoopback bool) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%s must be a valid URL", name)
	}
	if u.User != nil || u.Fragment != "" {
		return fmt.Errorf("%s must not include userinfo or a fragment", name)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if allowInsecureLoopback && isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("%s must use https unless oidc-allow-insecure-loopback is set for a loopback host", name)
	default:
		return fmt.Errorf("%s must use https unless oidc-allow-insecure-loopback is set for a loopback host", name)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// StallDiagnosisConfig is the playback stall sampler's configuration.
// UploadMbps is the operator's upload capacity in megabits per second; zero
// leaves analysis to estimate it from the peak sent.
type StallDiagnosisConfig struct {
	Enabled    bool
	Interval   time.Duration
	Retention  time.Duration
	UploadMbps float64
}

// Stall diagnosis limits.
const (
	stallDiagnosisMinInterval  = 5 * time.Second
	stallDiagnosisMaxInterval  = 5 * time.Minute
	stallDiagnosisMinRetention = time.Minute
	stallDiagnosisMaxRetention = 72 * time.Hour
)

func parseStallDiagnosis(c *StallDiagnosisConfig, lookupEnv func(string) (string, bool)) error {
	if value, ok := lookupEnv("BEAMFALL_STALL_DIAGNOSIS"); ok && value != "" {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "off", "false", "0":
			c.Enabled = false
		case "on", "true", "1":
			c.Enabled = true
		default:
			return fmt.Errorf("invalid BEAMFALL_STALL_DIAGNOSIS %q: want on or off", value)
		}
	}
	duration := func(name string, lo, hi time.Duration, dst *time.Duration) error {
		value, ok := lookupEnv(name)
		if !ok || value == "" {
			return nil
		}
		d, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("invalid %s: %w", name, err)
		}
		if d < lo || d > hi {
			return fmt.Errorf("invalid %s %v: want %v to %v", name, d, lo, hi)
		}
		*dst = d
		return nil
	}
	if err := duration("BEAMFALL_STALL_DIAGNOSIS_INTERVAL", stallDiagnosisMinInterval, stallDiagnosisMaxInterval, &c.Interval); err != nil {
		return err
	}
	if err := duration("BEAMFALL_STALL_DIAGNOSIS_RETENTION", stallDiagnosisMinRetention, stallDiagnosisMaxRetention, &c.Retention); err != nil {
		return err
	}
	if value, ok := lookupEnv("BEAMFALL_STALL_DIAGNOSIS_UPLOAD_MBPS"); ok && value != "" {
		mbps, err := strconv.ParseFloat(value, 64)
		if err != nil || mbps < 0 || math.IsNaN(mbps) || math.IsInf(mbps, 0) {
			return fmt.Errorf("invalid BEAMFALL_STALL_DIAGNOSIS_UPLOAD_MBPS %q: want a non-negative number", value)
		}
		c.UploadMbps = mbps
	}
	return nil
}
