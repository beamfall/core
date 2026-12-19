package decodeverify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/store"
)

// Library Doctor v1 default verification budgets (ADR-0180 §2–§3, pinned by
// ADR-0221 D1). These defaults are operator-overridable per library and form
// the assertable budget contract.
const (
	// DefaultTier1PeriodDays targets a whole-library partial re-hash pass every
	// 7 days (per-window file budget = library_files / target_period).
	DefaultTier1PeriodDays = 7
	// DefaultTier2PeriodDays targets a whole-library full-content hash pass
	// every 90 days (per-window byte budget = library_bytes / target_period).
	DefaultTier2PeriodDays = 90
	// DefaultTier2BaselineShareCap caps never-baselined files at 50% of each
	// Tier-2 window budget so sustained ingest cannot starve re-verification.
	DefaultTier2BaselineShareCap = 0.50
	// DefaultDecodeProbeSampleFraction samples at least 1% of library files
	// (or 1 file per container, whichever is greater).
	DefaultDecodeProbeSampleFraction = 0.01
	// DefaultDecodeProbeMinWindows is the minimum number of distributed decode
	// windows per sampled file (including a mandatory EOF-anchored tail window).
	DefaultDecodeProbeMinWindows = 4
	// DefaultDecodeProbeMaxBytesPerFile caps sampled decode work at 32 MiB/file.
	DefaultDecodeProbeMaxBytesPerFile int64 = 32 << 20
	// DefaultMissingGracePeriod is the grace window before an absent path is
	// surfaced as a dangling-row hygiene finding (ADR-0180 §6).
	DefaultMissingGracePeriod = 24 * time.Hour
	// DefaultReportRetention bounds the stored health report history (ADR-0180 §7).
	DefaultReportRetention = 30
)

// FindingKind classifies a Library Doctor finding (ADR-0180 §7).
type FindingKind string

const (
	FindingKindIntegrity    FindingKind = "integrity"
	FindingKindDecode       FindingKind = "decode"
	FindingKindCompleteness FindingKind = "completeness"
	FindingKindDuplicate    FindingKind = "duplicate"
	FindingKindHygiene      FindingKind = "hygiene"
)

// FindingSeverity ranks a Library Doctor finding.
type FindingSeverity string

const (
	SeverityCritical FindingSeverity = "critical"
	SeverityWarning  FindingSeverity = "warning"
	SeverityInfo     FindingSeverity = "info"
)

// Disposition records an operator's explicit judgment on a finding identity
// (ADR-0180 §7). Dispositions persist independently of bounded report history.
type Disposition string

const (
	DispositionFix    Disposition = "fix"
	DispositionIgnore Disposition = "ignore"
	DispositionDefer  Disposition = "defer"
)

// ClientClass identifies the client surface requesting a report so server-side
// suppression rules (ADR-0180 §4, invariant 8) apply before delivery.
type ClientClass string

const (
	ClientClassDirect   ClientClass = "direct"
	ClientClassAppStore ClientClass = "app-store"
)

// HealthState is the headline health status of a library report.
type HealthState string

const (
	HealthStateUnverified HealthState = "unverified"
	HealthStateHealthy    HealthState = "healthy"
	HealthStateWarning    HealthState = "warning"
	HealthStateCritical   HealthState = "critical"
)

// DoctorBudgets configures per-library verification budgets and cadence.
// Zero values fall back to the ADR-0221 D1 defaults.
type DoctorBudgets struct {
	Tier1PeriodDays           int
	Tier2PeriodDays           int
	Tier2BaselineShareCap     float64
	DecodeProbeOptIn          bool
	DecodeProbeSampleFraction float64
	DecodeProbeMaxBytes       int64
	MissingGracePeriod        time.Duration
	ConstrainedBox            bool
}

func (b DoctorBudgets) normalized() DoctorBudgets {
	if b.Tier1PeriodDays <= 0 {
		b.Tier1PeriodDays = DefaultTier1PeriodDays
	}
	if b.Tier2PeriodDays <= 0 {
		b.Tier2PeriodDays = DefaultTier2PeriodDays
	}
	if b.Tier2BaselineShareCap <= 0 || b.Tier2BaselineShareCap > 1 {
		b.Tier2BaselineShareCap = DefaultTier2BaselineShareCap
	}
	if b.DecodeProbeSampleFraction <= 0 || b.DecodeProbeSampleFraction > 1 {
		b.DecodeProbeSampleFraction = DefaultDecodeProbeSampleFraction
	}
	if b.DecodeProbeMaxBytes <= 0 {
		b.DecodeProbeMaxBytes = DefaultDecodeProbeMaxBytesPerFile
	}
	if b.MissingGracePeriod <= 0 {
		b.MissingGracePeriod = DefaultMissingGracePeriod
	}
	return b
}

// DoctorFile describes one indexed media file in the file plane evaluated by
// the Library Doctor.
type DoctorFile struct {
	MediaID             store.MediaID
	LibraryID           store.LibraryID
	HomeNodeID          string
	WorkKey             string
	Path                string
	MountRoot           string
	MountHealthy        bool
	Container           string
	SizeBytes           int64
	ModTime             time.Time
	LinkCount           int
	ContentFingerprint  string
	PartialHash         string
	FullHash            string
	LastTier1VerifiedAt time.Time
	LastTier2VerifiedAt time.Time
	MissingSince        *time.Time
	DurationSeconds     int
	// File-intrinsic technical evidence for quality-ranked dedupe (ADR-0180 §5).
	VideoHeight      int
	VideoCodec       string
	BitrateBPS       int64
	HDRFormat        string
	AudioChannels    int
	CutTag           string
	IntegritySuspect bool
}

// MutationTrail records sanctioned content mutations (ADR-0173 §5 tag
// write-back and ADR-0174 §4 encode/remux succession) consumed as the doctor's
// first classification step before declaring bitrot (ADR-0180 §2).
type MutationTrail struct {
	// SuccessionEdges maps old fingerprint/hash -> new fingerprint/hash.
	SuccessionEdges map[string]string
	// CommittedWriteBacks maps file path -> new full hash after atomic replace.
	CommittedWriteBacks map[string]string
	// InterruptedWriteBacks marks paths whose two-phase write-back crashed
	// between intent and commit.
	InterruptedWriteBacks map[string]bool
}

// ContainerManifest is scraper-supplied declared data naming expected children
// for a generic container entity (ADR-0180 §4). Core holds zero domain
// vocabulary: LabelTemplate is plugin-declared data.
type ContainerManifest struct {
	ContainerID      string
	Ordered          bool
	ExpectedOrdinals []int
	PresentOrdinals  []int
	ExpectedMembers  []string
	PresentMembers   []string
	LabelTemplate    string
}

// SidecarEntry represents one companion file discovered on disk alongside a
// library's media files (ADR-0180 §6).
type SidecarEntry struct {
	Path               string
	CompanionMediaPath string
	Registered         bool
	HasProvenance      bool
	HasDerivedEdge     bool
	Locked             bool
	GeneratedAsset     bool
}

// TierCoverage reports honest verification coverage for one hash tier
// (ADR-0180 §2, ADR-0221 D1).
type TierCoverage struct {
	WindowBudget        int64
	WindowSpent         int64
	FilesProcessed      int
	SuspendedByPlayback bool
	VerifiedBytes       int64
	TotalBytes          int64
	CoverageFraction    float64
}

// DuplicateRankEntry ranks one candidate file within a duplicate group.
type DuplicateRankEntry struct {
	MediaID          store.MediaID
	Path             string
	Fingerprint      string
	Score            int
	IntegritySuspect bool
	Recommendation   string // "keep" | "trash" | "keep-as-version" | "shared-hardlink"
	Reasons          []string
}

// Finding is one typed diagnostic emitted by a Library Doctor run.
type Finding struct {
	Identity     string
	Kind         FindingKind
	Code         string
	Severity     FindingSeverity
	Summary      string
	EvidenceHash string
	Actions      []string
	// DuplicateGroup is populated for duplicate findings.
	DuplicateGroup []DuplicateRankEntry
	// RequiresSuspectConfirmation is true if keeping a suspect file while
	// trashing a verified sibling would destroy the last known-good copy.
	RequiresSuspectConfirmation bool
}

// HealthReport is a stored, versioned Library Doctor artifact (ADR-0180 §7).
type HealthReport struct {
	Version        int
	ReportID       string
	LibraryID      store.LibraryID
	GeneratedAt    time.Time
	HeadlineState  HealthState
	Tier1          TierCoverage
	Tier2          TierCoverage
	DecodeProbed   int
	Findings       []Finding
	IgnoredCount   int
	SeverityCounts map[FindingSeverity]int
}

// DispositionRecord stores an operator disposition keyed by stable finding
// identity and bound to the evidence hash that produced it (ADR-0180 §7).
type DispositionRecord struct {
	Identity     string
	Disposition  Disposition
	EvidenceHash string
	RecordedAt   time.Time
}

// DispositionStore persists finding dispositions independently of bounded
// report retention so history pruning never drops operator judgments.
type DispositionStore struct {
	records map[string]DispositionRecord
}

// NewDispositionStore creates an empty finding-identity-keyed disposition store.
func NewDispositionStore() *DispositionStore {
	return &DispositionStore{records: make(map[string]DispositionRecord)}
}

// Set records a disposition for identity bound to evidenceHash.
func (d *DispositionStore) Set(identity string, disp Disposition, evidenceHash string, now time.Time) {
	if d.records == nil {
		d.records = make(map[string]DispositionRecord)
	}
	d.records[identity] = DispositionRecord{
		Identity:     identity,
		Disposition:  disp,
		EvidenceHash: evidenceHash,
		RecordedAt:   now.UTC(),
	}
}

// Active returns the disposition if one exists and still matches evidenceHash.
// When underlying evidence changes, the stale disposition is invalidated and
// the finding resurfaces (ADR-0180 §7).
func (d *DispositionStore) Active(identity, evidenceHash string) (DispositionRecord, bool) {
	if d == nil {
		return DispositionRecord{}, false
	}
	rec, ok := d.records[identity]
	if !ok || rec.EvidenceHash != evidenceHash {
		return DispositionRecord{}, false
	}
	return rec, true
}

// ReportHistory keeps a bounded history of health reports without touching
// DispositionStore (ADR-0180 §7).
type ReportHistory struct {
	limit   int
	reports []HealthReport
}

// NewReportHistory creates a bounded report history store.
func NewReportHistory(limit int) *ReportHistory {
	if limit <= 0 {
		limit = DefaultReportRetention
	}
	return &ReportHistory{limit: limit}
}

// Append stores report and prunes oldest snapshots beyond the retention limit.
func (h *ReportHistory) Append(report HealthReport) {
	h.reports = append(h.reports, report)
	if len(h.reports) > h.limit {
		h.reports = append([]HealthReport(nil), h.reports[len(h.reports)-h.limit:]...)
	}
}

// Reports returns stored reports in chronological order.
func (h *ReportHistory) Reports() []HealthReport {
	out := make([]HealthReport, len(h.reports))
	copy(out, h.reports)
	return out
}

// DoctorInput supplies the snapshot of a library evaluated in one doctor window.
type DoctorInput struct {
	LibraryID    store.LibraryID
	Now          time.Time
	Budgets      DoctorBudgets
	Governor     *governor.Governor
	Verifier     Verifier
	Files        []*DoctorFile
	Trail        MutationTrail
	Manifests    []ContainerManifest
	Sidecars     []SidecarEntry
	Dispositions *DispositionStore
}

// ComputePartialHash computes a bounded partial SHA-256 hash over the first
// and last 64 KiB of path (plus file size) for Tier-1 verification.
func ComputePartialHash(path string) (string, int64, time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", 0, time.Time{}, err
	}
	const chunk = 64 * 1024
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "size:%d:", info.Size())
	buf := make([]byte, chunk)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", 0, time.Time{}, err
	}
	_, _ = h.Write(buf[:n])
	if info.Size() > chunk {
		offset := info.Size() - chunk
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return "", 0, time.Time{}, err
		}
		n2, err := io.ReadFull(f, buf)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return "", 0, time.Time{}, err
		}
		_, _ = h.Write(buf[:n2])
	}
	return hex.EncodeToString(h.Sum(nil)), info.Size(), info.ModTime().UTC(), nil
}

// ComputeFullHash computes the full-content SHA-256 hash of path for Tier-2
// verification.
func ComputeFullHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// RunLibraryDoctor executes one budgeted Library Doctor pass (ADR-0180 §1–§8
// and ADR-0221 D1) and returns a stored-shape HealthReport.
func RunLibraryDoctor(ctx context.Context, in DoctorInput) (HealthReport, error) {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	budgets := in.Budgets.normalized()
	report := HealthReport{
		Version:        1,
		ReportID:       fmt.Sprintf("doctor-%s-%d", in.LibraryID, now.UnixNano()),
		LibraryID:      in.LibraryID,
		GeneratedAt:    now.UTC(),
		SeverityCounts: map[FindingSeverity]int{},
	}

	var rawFindings []Finding

	// 1. Tier 0 / Tier 1 / Tier 2 budgeted integrity verification (ADR-0180 §2 + ADR-0221 D1).
	tier1Cov, tier2Cov, integrityFindings, err := runIntegrityTiers(ctx, in.Files, in.Trail, budgets, in.Governor, now)
	if err != nil {
		return HealthReport{}, err
	}
	report.Tier1 = tier1Cov
	report.Tier2 = tier2Cov
	rawFindings = append(rawFindings, integrityFindings...)

	// 2. Opt-in sampled decode-probe (ADR-0180 §3 + ADR-0221 D1).
	if budgets.DecodeProbeOptIn && in.Verifier != nil {
		probed, decodeFindings, err := runDecodeProbeSample(ctx, in.Files, budgets, in.Governor, in.Verifier)
		if err != nil {
			return HealthReport{}, err
		}
		report.DecodeProbed = probed
		rawFindings = append(rawFindings, decodeFindings...)
	}

	// 3. Domain-agnostic completeness gap engine (ADR-0180 §4).
	rawFindings = append(rawFindings, evaluateCompleteness(in.Manifests)...)

	// 4. Exact & identity duplicate detection with ranked keep-recommendations (ADR-0180 §5).
	rawFindings = append(rawFindings, evaluateDuplicates(in.Files)...)

	// 5. Sidecar & dangling-row hygiene (ADR-0180 §6).
	rawFindings = append(rawFindings, evaluateHygiene(in.Files, in.Sidecars, budgets.MissingGracePeriod, now)...)

	// 6. Apply persisted finding-identity dispositions (ADR-0180 §7).
	for _, f := range rawFindings {
		if rec, ok := in.Dispositions.Active(f.Identity, f.EvidenceHash); ok && rec.Disposition == DispositionIgnore {
			report.IgnoredCount++
			continue
		}
		report.Findings = append(report.Findings, f)
	}
	recomputeReportSummary(&report)
	return report, nil
}

// FilterReportForClient applies server-side client-class suppression
// (ADR-0180 §4, invariant 8): App Store binaries receive zero completeness
// findings and their headline health state and severity counts are recomputed
// excluding suppressed kinds.
func FilterReportForClient(report HealthReport, class ClientClass) HealthReport {
	if class != ClientClassAppStore {
		return report
	}
	filtered := report
	filtered.Findings = nil
	filtered.SeverityCounts = map[FindingSeverity]int{}
	for _, f := range report.Findings {
		if f.Kind == FindingKindCompleteness {
			continue
		}
		filtered.Findings = append(filtered.Findings, f)
	}
	recomputeReportSummary(&filtered)
	return filtered
}

func recomputeReportSummary(r *HealthReport) {
	r.SeverityCounts = map[FindingSeverity]int{
		SeverityCritical: 0,
		SeverityWarning:  0,
		SeverityInfo:     0,
	}
	for _, f := range r.Findings {
		r.SeverityCounts[f.Severity]++
	}
	switch {
	case r.SeverityCounts[SeverityCritical] > 0:
		r.HeadlineState = HealthStateCritical
	case r.SeverityCounts[SeverityWarning] > 0:
		r.HeadlineState = HealthStateWarning
	case r.Tier2.TotalBytes > 0 && r.Tier2.CoverageFraction == 0:
		// ADR-0221 D1: a library that has never completed Tier-2 verification
		// reports 0% verified, never "healthy".
		r.HeadlineState = HealthStateUnverified
	default:
		r.HeadlineState = HealthStateHealthy
	}
}

func runIntegrityTiers(ctx context.Context, files []*DoctorFile, trail MutationTrail, budgets DoctorBudgets, gov *governor.Governor, now time.Time) (TierCoverage, TierCoverage, []Finding, error) {
	var totalBytes int64
	var present []*DoctorFile
	for _, f := range files {
		if f.MissingSince != nil || f.Path == "" {
			continue
		}
		present = append(present, f)
		totalBytes += f.SizeBytes
	}

	// Derive per-window budgets from library size / target period (ADR-0221 D1).
	tier1BudgetFiles := int64(math.Ceil(float64(len(present)) / float64(budgets.Tier1PeriodDays)))
	if len(present) > 0 && tier1BudgetFiles < 1 {
		tier1BudgetFiles = 1
	}
	tier2BudgetBytes := int64(math.Ceil(float64(totalBytes) / float64(budgets.Tier2PeriodDays)))
	if totalBytes > 0 && tier2BudgetBytes < 1 {
		tier2BudgetBytes = 1
	}

	t1 := TierCoverage{WindowBudget: tier1BudgetFiles, TotalBytes: totalBytes}
	t2 := TierCoverage{WindowBudget: tier2BudgetBytes, TotalBytes: totalBytes}

	// Suspended entirely while any playback session is admitted on a constrained
	// box; unspent budget does NOT roll forward (ADR-0221 D1).
	if budgets.ConstrainedBox && gov != nil && gov.ActiveTranscodes() > 0 {
		t1.SuspendedByPlayback = true
		t2.SuspendedByPlayback = true
		computeTierCoverage(&t1, present, now.Add(-time.Duration(budgets.Tier1PeriodDays)*24*time.Hour), true)
		computeTierCoverage(&t2, present, now.Add(-time.Duration(budgets.Tier2PeriodDays)*24*time.Hour), false)
		return t1, t2, nil, nil
	}

	var findings []Finding
	escalated := make(map[*DoctorFile]bool)

	// Tier 0: presence/shape check; unexplained size/mtime change escalates to Tier 2.
	for _, f := range present {
		if ctx.Err() != nil {
			return t1, t2, findings, ctx.Err()
		}
		if trail.InterruptedWriteBacks[f.Path] {
			findings = append(findings, Finding{
				Identity:     "integrity:interrupted-writeback:" + f.Path,
				Kind:         FindingKindIntegrity,
				Code:         "interrupted-writeback",
				Severity:     SeverityWarning,
				Summary:      fmt.Sprintf("Interrupted tag write-back on %s", filepath.Base(f.Path)),
				EvidenceHash: hashStrings("interrupted-writeback", f.Path, f.ContentFingerprint),
				Actions:      []string{"inspect", "rebaseline"},
			})
			continue
		}
		info, err := os.Stat(f.Path)
		if err != nil {
			continue
		}
		if (f.SizeBytes > 0 && info.Size() != f.SizeBytes) || (!f.ModTime.IsZero() && !info.ModTime().UTC().Equal(f.ModTime.UTC())) {
			escalated[f] = true
		}
	}

	// Tier 1: partial re-hash bounded by tier1BudgetFiles, oldest-verified-first.
	t1Order := append([]*DoctorFile(nil), present...)
	sort.Slice(t1Order, func(i, j int) bool {
		if !t1Order[i].LastTier1VerifiedAt.Equal(t1Order[j].LastTier1VerifiedAt) {
			return t1Order[i].LastTier1VerifiedAt.Before(t1Order[j].LastTier1VerifiedAt)
		}
		return t1Order[i].Path < t1Order[j].Path
	})
	for _, f := range t1Order {
		if ctx.Err() != nil {
			return t1, t2, findings, ctx.Err()
		}
		if t1.WindowSpent >= t1.WindowBudget {
			break
		}
		partial, _, _, err := ComputePartialHash(f.Path)
		if err != nil {
			continue
		}
		t1.WindowSpent++
		t1.FilesProcessed++
		if f.PartialHash == "" {
			f.PartialHash = partial
			f.LastTier1VerifiedAt = now.UTC()
		} else if partial != f.PartialHash {
			// Escalate mismatch to Tier 2 classification (sanctioned vs bitrot).
			escalated[f] = true
		} else {
			f.LastTier1VerifiedAt = now.UTC()
		}
	}

	// Tier 2: full-content hash bounded by tier2BudgetBytes.
	// Never-baselined files run first but are capped at 50% of the window budget
	// (ADR-0221 D1) so sustained ingest cannot starve re-verification.
	baselineCap := int64(float64(t2.WindowBudget) * budgets.Tier2BaselineShareCap)
	var neverBaselined, alreadyBaselined []*DoctorFile
	for _, f := range present {
		if escalated[f] {
			// Escalated files are verified immediately regardless of baseline split.
			alreadyBaselined = append(alreadyBaselined, f)
			continue
		}
		if f.FullHash == "" {
			neverBaselined = append(neverBaselined, f)
		} else {
			alreadyBaselined = append(alreadyBaselined, f)
		}
	}
	sort.Slice(neverBaselined, func(i, j int) bool { return neverBaselined[i].Path < neverBaselined[j].Path })
	sort.Slice(alreadyBaselined, func(i, j int) bool {
		ei, ej := escalated[alreadyBaselined[i]], escalated[alreadyBaselined[j]]
		if ei != ej {
			return ei
		}
		if !alreadyBaselined[i].LastTier2VerifiedAt.Equal(alreadyBaselined[j].LastTier2VerifiedAt) {
			return alreadyBaselined[i].LastTier2VerifiedAt.Before(alreadyBaselined[j].LastTier2VerifiedAt)
		}
		return alreadyBaselined[i].Path < alreadyBaselined[j].Path
	})

	var baselineSpent int64
	for _, f := range neverBaselined {
		if ctx.Err() != nil {
			return t1, t2, findings, ctx.Err()
		}
		cost := max(int64(1), f.SizeBytes)
		if t2.WindowSpent+cost > t2.WindowBudget || (len(alreadyBaselined) > 0 && baselineSpent+cost > baselineCap) {
			continue
		}
		full, err := ComputeFullHash(f.Path)
		if err != nil {
			continue
		}
		f.FullHash = full
		f.LastTier2VerifiedAt = now.UTC()
		f.IntegritySuspect = false
		t2.WindowSpent += cost
		baselineSpent += cost
		t2.FilesProcessed++
	}

	for _, f := range alreadyBaselined {
		if ctx.Err() != nil {
			return t1, t2, findings, ctx.Err()
		}
		cost := max(int64(1), f.SizeBytes)
		if !escalated[f] && t2.WindowSpent+cost > t2.WindowBudget {
			continue
		}
		full, err := ComputeFullHash(f.Path)
		if err != nil {
			continue
		}
		if !escalated[f] {
			t2.WindowSpent += cost
		}
		t2.FilesProcessed++
		if f.FullHash == "" {
			f.FullHash = full
			f.LastTier2VerifiedAt = now.UTC()
			f.IntegritySuspect = false
			continue
		}
		if full == f.FullHash {
			f.LastTier2VerifiedAt = now.UTC()
			f.IntegritySuspect = false
			continue
		}
		// Classify mismatch BEFORE emitting bitrot (ADR-0180 §2).
		if isSanctionedMutation(f, full, trail) {
			f.FullHash = full
			if partial, sz, mt, err := ComputePartialHash(f.Path); err == nil {
				f.PartialHash = partial
				f.SizeBytes = sz
				f.ModTime = mt
			}
			f.LastTier1VerifiedAt = now.UTC()
			f.LastTier2VerifiedAt = now.UTC()
			f.IntegritySuspect = false
			continue
		}
		f.IntegritySuspect = true
		findings = append(findings, Finding{
			Identity:     "integrity:bitrot:" + f.ContentFingerprint,
			Kind:         FindingKindIntegrity,
			Code:         "bitrot-mismatch",
			Severity:     SeverityCritical,
			Summary:      fmt.Sprintf("Unexplained checksum mismatch on %s", filepath.Base(f.Path)),
			EvidenceHash: hashStrings("bitrot", f.ContentFingerprint, f.FullHash, full),
			Actions:      []string{"restore-from-backup", "re-acquire", "accept-and-rebaseline"},
		})
	}

	computeTierCoverage(&t1, present, now.Add(-time.Duration(budgets.Tier1PeriodDays)*24*time.Hour), true)
	computeTierCoverage(&t2, present, now.Add(-time.Duration(budgets.Tier2PeriodDays)*24*time.Hour), false)
	return t1, t2, findings, nil
}

func isSanctionedMutation(f *DoctorFile, observedFullHash string, trail MutationTrail) bool {
	if committed, ok := trail.CommittedWriteBacks[f.Path]; ok && committed == observedFullHash {
		return true
	}
	if next, ok := trail.SuccessionEdges[f.FullHash]; ok && next == observedFullHash {
		return true
	}
	if next, ok := trail.SuccessionEdges[f.ContentFingerprint]; ok && next == observedFullHash {
		return true
	}
	return false
}

func computeTierCoverage(cov *TierCoverage, present []*DoctorFile, cutoff time.Time, tier1 bool) {
	var verified int64
	for _, f := range present {
		var ts time.Time
		if tier1 {
			ts = f.LastTier1VerifiedAt
		} else {
			ts = f.LastTier2VerifiedAt
		}
		if !ts.IsZero() && !ts.Before(cutoff) && !f.IntegritySuspect {
			verified += f.SizeBytes
		}
	}
	cov.VerifiedBytes = verified
	if cov.TotalBytes > 0 {
		cov.CoverageFraction = float64(verified) / float64(cov.TotalBytes)
	}
}

// DecodeProbeSampleSelection selects the files to decode-probe under ADR-0221
// D1: the greater of 1% of library files or 1 file per distinct container.
func DecodeProbeSampleSelection(files []*DoctorFile, sampleFraction float64) []*DoctorFile {
	if sampleFraction <= 0 {
		sampleFraction = DefaultDecodeProbeSampleFraction
	}
	var present []*DoctorFile
	for _, f := range files {
		if f.MissingSince == nil && f.Path != "" {
			present = append(present, f)
		}
	}
	if len(present) == 0 {
		return nil
	}
	sort.Slice(present, func(i, j int) bool { return present[i].Path < present[j].Path })

	selected := make([]*DoctorFile, 0)
	seenFile := make(map[*DoctorFile]bool)
	seenContainer := make(map[string]bool)

	// Guarantee at least one file per distinct container.
	for _, f := range present {
		c := strings.ToLower(strings.TrimSpace(f.Container))
		if c == "" {
			c = strings.ToLower(filepath.Ext(f.Path))
		}
		if !seenContainer[c] {
			seenContainer[c] = true
			selected = append(selected, f)
			seenFile[f] = true
		}
	}

	target := int(math.Ceil(float64(len(present)) * sampleFraction))
	for _, f := range present {
		if len(selected) >= target {
			break
		}
		if !seenFile[f] {
			selected = append(selected, f)
			seenFile[f] = true
		}
	}
	return selected
}

func runDecodeProbeSample(ctx context.Context, files []*DoctorFile, budgets DoctorBudgets, gov *governor.Governor, verifier Verifier) (int, []Finding, error) {
	if budgets.ConstrainedBox && gov != nil && gov.ActiveTranscodes() > 0 {
		return 0, nil, nil
	}
	sample := DecodeProbeSampleSelection(files, budgets.DecodeProbeSampleFraction)
	var findings []Finding
	probed := 0
	for _, f := range sample {
		if ctx.Err() != nil {
			return probed, findings, ctx.Err()
		}
		broken, err := verifier.DecodeVerify(ctx, f.Path, f.DurationSeconds)
		if err != nil {
			continue
		}
		probed++
		if broken {
			f.IntegritySuspect = true
			findings = append(findings, Finding{
				Identity:     "decode:corrupt:" + f.ContentFingerprint,
				Kind:         FindingKindDecode,
				Code:         "decode-probe-failed",
				Severity:     SeverityCritical,
				Summary:      fmt.Sprintf("Decode probe detected corruption or truncation in %s", filepath.Base(f.Path)),
				EvidenceHash: hashStrings("decode-probe", f.ContentFingerprint, f.Path),
				Actions:      []string{"restore-from-backup", "re-acquire"},
			})
		}
	}
	return probed, findings, nil
}

// evaluateCompleteness computes domain-agnostic container/collection gaps from
// plugin-declared manifests (ADR-0180 §4). Plugins that declare no manifests
// produce zero findings.
func evaluateCompleteness(manifests []ContainerManifest) []Finding {
	var findings []Finding
	for _, m := range manifests {
		if m.Ordered {
			present := make(map[int]bool, len(m.PresentOrdinals))
			for _, ord := range m.PresentOrdinals {
				present[ord] = true
			}
			var missing []int
			for _, ord := range m.ExpectedOrdinals {
				if !present[ord] {
					missing = append(missing, ord)
				}
			}
			if len(missing) == 0 {
				continue
			}
			sort.Ints(missing)
			parts := make([]string, len(missing))
			for i, ord := range missing {
				parts[i] = fmt.Sprintf("%d", ord)
			}
			summary := fmt.Sprintf("Container %s is missing ordinals %s", m.ContainerID, strings.Join(parts, ", "))
			if strings.TrimSpace(m.LabelTemplate) != "" {
				summary = strings.ReplaceAll(m.LabelTemplate, "{missing}", strings.Join(parts, ", "))
			}
			findings = append(findings, Finding{
				Identity:     "completeness:ordered:" + m.ContainerID,
				Kind:         FindingKindCompleteness,
				Code:         "ordered-container-gap",
				Severity:     SeverityInfo,
				Summary:      summary,
				EvidenceHash: hashStrings("ordered-gap", m.ContainerID, strings.Join(parts, ",")),
				Actions:      []string{"ignore", "defer"},
			})
			continue
		}

		present := make(map[string]bool, len(m.PresentMembers))
		for _, member := range m.PresentMembers {
			present[member] = true
		}
		var missing []string
		for _, member := range m.ExpectedMembers {
			if !present[member] {
				missing = append(missing, member)
			}
		}
		if len(missing) == 0 {
			continue
		}
		sort.Strings(missing)
		summary := fmt.Sprintf("Collection %s is missing %d of %d members", m.ContainerID, len(missing), len(m.ExpectedMembers))
		if strings.TrimSpace(m.LabelTemplate) != "" {
			summary = strings.ReplaceAll(m.LabelTemplate, "{missing}", strings.Join(missing, ", "))
		}
		findings = append(findings, Finding{
			Identity:     "completeness:unordered:" + m.ContainerID,
			Kind:         FindingKindCompleteness,
			Code:         "unordered-collection-gap",
			Severity:     SeverityInfo,
			Summary:      summary,
			EvidenceHash: hashStrings("unordered-gap", m.ContainerID, strings.Join(missing, ",")),
			Actions:      []string{"ignore", "defer"},
		})
	}
	return findings
}

// evaluateDuplicates detects exact duplicates (same home node + same
// fingerprint, respecting hardlinks) and Versions-literate identity duplicates
// with quality-ranked keep-recommendations (ADR-0180 §5).
func evaluateDuplicates(files []*DoctorFile) []Finding {
	var findings []Finding

	// 1. Exact duplicates within the same home node (cross-node candidates are
	// NEVER formed per ADR-0123 / ADR-0180 §5).
	type exactKey struct {
		node        string
		fingerprint string
	}
	exactGroups := make(map[exactKey][]*DoctorFile)
	for _, f := range files {
		if f.MissingSince != nil || f.ContentFingerprint == "" {
			continue
		}
		k := exactKey{node: f.HomeNodeID, fingerprint: f.ContentFingerprint}
		exactGroups[k] = append(exactGroups[k], f)
	}
	exactKeys := make([]exactKey, 0, len(exactGroups))
	for k, grp := range exactGroups {
		if len(grp) > 1 {
			exactKeys = append(exactKeys, k)
		}
	}
	sort.Slice(exactKeys, func(i, j int) bool {
		if exactKeys[i].node != exactKeys[j].node {
			return exactKeys[i].node < exactKeys[j].node
		}
		return exactKeys[i].fingerprint < exactKeys[j].fingerprint
	})
	for _, k := range exactKeys {
		grp := exactGroups[k]
		allHardlinked := true
		for _, f := range grp {
			if f.LinkCount <= 1 {
				allHardlinked = false
				break
			}
		}
		ranked := rankDuplicateGroup(grp, allHardlinked, false)
		ids := make([]string, len(grp))
		for i, f := range grp {
			ids[i] = f.Path
		}
		sort.Strings(ids)
		if allHardlinked {
			findings = append(findings, Finding{
				Identity:       "duplicate:hardlink:" + k.node + ":" + k.fingerprint,
				Kind:           FindingKindDuplicate,
				Code:           "shared-hardlink",
				Severity:       SeverityInfo,
				Summary:        fmt.Sprintf("%d hardlinked paths share storage for fingerprint %s", len(grp), k.fingerprint),
				EvidenceHash:   hashStrings("hardlink", k.node, k.fingerprint, strings.Join(ids, "|")),
				Actions:        []string{"ignore"},
				DuplicateGroup: ranked,
			})
			continue
		}
		findings = append(findings, Finding{
			Identity:       "duplicate:exact:" + k.node + ":" + k.fingerprint,
			Kind:           FindingKindDuplicate,
			Code:           "exact-duplicate",
			Severity:       SeverityWarning,
			Summary:        fmt.Sprintf("%d exact duplicate files on node %s", len(grp), k.node),
			EvidenceHash:   hashStrings("exact-dup", k.node, k.fingerprint, strings.Join(ids, "|")),
			Actions:        []string{"merge-and-trash", "keep-as-version", "ignore"},
			DuplicateGroup: ranked,
		})
	}

	// 2. Identity duplicates: distinct files sharing a WorkKey (canonical work).
	workGroups := make(map[string][]*DoctorFile)
	for _, f := range files {
		if f.MissingSince != nil || f.WorkKey == "" {
			continue
		}
		workGroups[f.WorkKey] = append(workGroups[f.WorkKey], f)
	}
	workKeys := make([]string, 0, len(workGroups))
	for k, grp := range workGroups {
		if len(grp) > 1 {
			workKeys = append(workKeys, k)
		}
	}
	sort.Strings(workKeys)
	for _, wk := range workKeys {
		grp := workGroups[wk]
		// Skip if all files share the same fingerprint on the same node (already
		// handled as exact duplicates above).
		distinctFP := make(map[string]bool)
		for _, f := range grp {
			distinctFP[f.ContentFingerprint] = true
		}
		if len(distinctFP) <= 1 {
			continue
		}
		// Versions-literate classification: distinct quality classes (e.g. 4K HDR
		// vs 1080p SDR) or distinct cuts are legitimate Version pairs, not waste.
		distinctClasses := make(map[string]bool)
		for _, f := range grp {
			distinctClasses[qualityClassKey(f)] = true
		}
		versionPair := len(distinctClasses) == len(grp)
		ranked := rankDuplicateGroup(grp, false, versionPair)
		ids := make([]string, len(grp))
		for i, f := range grp {
			ids[i] = f.ContentFingerprint + "@" + f.Path
		}
		sort.Strings(ids)
		if versionPair {
			findings = append(findings, Finding{
				Identity:       "duplicate:version-pair:" + wk,
				Kind:           FindingKindDuplicate,
				Code:           "keep-as-version",
				Severity:       SeverityInfo,
				Summary:        fmt.Sprintf("Work %s has %d distinct quality/cut versions", wk, len(grp)),
				EvidenceHash:   hashStrings("version-pair", wk, strings.Join(ids, "|")),
				Actions:        []string{"keep-as-version", "ignore"},
				DuplicateGroup: ranked,
			})
			continue
		}
		findings = append(findings, Finding{
			Identity:       "duplicate:identity:" + wk,
			Kind:           FindingKindDuplicate,
			Code:           "identity-duplicate",
			Severity:       SeverityWarning,
			Summary:        fmt.Sprintf("Work %s has %d redundant same-class files", wk, len(grp)),
			EvidenceHash:   hashStrings("identity-dup", wk, strings.Join(ids, "|")),
			Actions:        []string{"merge-and-trash", "keep-as-version", "ignore"},
			DuplicateGroup: ranked,
		})
	}
	return findings
}

// RequiresSuspectKeepConfirmation reports whether an operator's chosen keep set
// keeps an integrity-suspect file while trashing a verified sibling (ADR-0180 §5).
func RequiresSuspectKeepConfirmation(group []DuplicateRankEntry, keepPaths map[string]bool) bool {
	keptSuspect := false
	trashedVerified := false
	for _, entry := range group {
		if keepPaths[entry.Path] {
			if entry.IntegritySuspect {
				keptSuspect = true
			}
		} else {
			if !entry.IntegritySuspect {
				trashedVerified = true
			}
		}
	}
	return keptSuspect && trashedVerified
}

func qualityClassKey(f *DoctorFile) string {
	tier := "sd"
	switch {
	case f.VideoHeight >= 2160:
		tier = "4k"
	case f.VideoHeight >= 1080:
		tier = "1080p"
	case f.VideoHeight >= 720:
		tier = "720p"
	}
	hdr := "sdr"
	if strings.TrimSpace(f.HDRFormat) != "" && !strings.EqualFold(f.HDRFormat, "sdr") {
		hdr = strings.ToLower(strings.TrimSpace(f.HDRFormat))
	}
	return tier + ":" + hdr + ":" + strings.ToLower(strings.TrimSpace(f.CutTag))
}

func rankDuplicateGroup(grp []*DoctorFile, allHardlinked, versionPair bool) []DuplicateRankEntry {
	entries := make([]DuplicateRankEntry, len(grp))
	for i, f := range grp {
		score, reasons := scoreFileQuality(f)
		entries[i] = DuplicateRankEntry{
			MediaID:          f.MediaID,
			Path:             f.Path,
			Fingerprint:      f.ContentFingerprint,
			Score:            score,
			IntegritySuspect: f.IntegritySuspect,
			Reasons:          reasons,
		}
	}
	// ADR-0180 §5: an integrity-suspect file NEVER outranks a verified sibling.
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IntegritySuspect != entries[j].IntegritySuspect {
			return !entries[i].IntegritySuspect
		}
		if entries[i].Score != entries[j].Score {
			return entries[i].Score > entries[j].Score
		}
		return entries[i].Path < entries[j].Path
	})
	for i := range entries {
		switch {
		case allHardlinked:
			entries[i].Recommendation = "shared-hardlink"
		case versionPair:
			entries[i].Recommendation = "keep-as-version"
		case i == 0:
			entries[i].Recommendation = "keep"
		default:
			entries[i].Recommendation = "trash"
		}
	}
	return entries
}

func scoreFileQuality(f *DoctorFile) (int, []string) {
	score := 0
	var reasons []string
	if f.IntegritySuspect {
		reasons = append(reasons, "integrity-suspect")
	} else {
		reasons = append(reasons, "verified")
	}
	if f.VideoHeight > 0 {
		score += f.VideoHeight
		reasons = append(reasons, fmt.Sprintf("%dp", f.VideoHeight))
	}
	switch strings.ToLower(strings.TrimSpace(f.HDRFormat)) {
	case "dolby-vision", "dv":
		score += 400
		reasons = append(reasons, "dv")
	case "hdr10+", "hdr10":
		score += 300
		reasons = append(reasons, strings.ToLower(f.HDRFormat))
	}
	switch strings.ToLower(strings.TrimSpace(f.VideoCodec)) {
	case "av1":
		score += 250
	case "hevc", "h265":
		score += 200
	case "h264", "avc":
		score += 100
	}
	if f.BitrateBPS > 0 {
		score += int(min(f.BitrateBPS/100_000, 500))
	}
	if f.AudioChannels > 2 {
		score += f.AudioChannels * 20
	}
	return score, reasons
}

// evaluateHygiene detects orphaned unregistered sidecars and dangling rows
// past their grace period, distinguishing vanished mounts from missing paths
// on a healthy mount (ADR-0180 §6).
func evaluateHygiene(files []*DoctorFile, sidecars []SidecarEntry, grace time.Duration, now time.Time) []Finding {
	var findings []Finding
	presentPaths := make(map[string]bool, len(files))
	for _, f := range files {
		if f.MissingSince == nil && f.Path != "" {
			presentPaths[f.Path] = true
			continue
		}
		if f.MissingSince != nil && now.Sub(*f.MissingSince) >= grace {
			code := "dangling-row-healthy-mount"
			severity := SeverityWarning
			summary := fmt.Sprintf("Missing file on healthy mount: %s", filepath.Base(f.Path))
			if !f.MountHealthy {
				code = "dangling-row-mount-missing"
				severity = SeverityInfo
				summary = fmt.Sprintf("Missing file on vanished mount %s: %s", f.MountRoot, filepath.Base(f.Path))
			}
			findings = append(findings, Finding{
				Identity:     "hygiene:dangling:" + f.ContentFingerprint,
				Kind:         FindingKindHygiene,
				Code:         code,
				Severity:     severity,
				Summary:      summary,
				EvidenceHash: hashStrings(code, f.ContentFingerprint, f.Path),
				Actions:      []string{"wait", "re-point", "trash-row"},
			})
		}
	}

	for _, sc := range sidecars {
		// ADR-0180 §6: server-owned generated assets are never operator-facing
		// orphan findings.
		if sc.GeneratedAsset {
			continue
		}
		// Consult the sidecar registry first: a live registry record (provenance,
		// derived-from edge, or lock) is NEVER classified orphaned on name
		// matching grounds alone.
		if sc.Registered && (sc.HasProvenance || sc.HasDerivedEdge || sc.Locked) {
			continue
		}
		if presentPaths[sc.CompanionMediaPath] {
			continue
		}
		findings = append(findings, Finding{
			Identity:     "hygiene:orphan-sidecar:" + sc.Path,
			Kind:         FindingKindHygiene,
			Code:         "orphaned-sidecar",
			Severity:     SeverityInfo,
			Summary:      fmt.Sprintf("Orphaned sidecar %s", filepath.Base(sc.Path)),
			EvidenceHash: hashStrings("orphan-sidecar", sc.Path, sc.CompanionMediaPath),
			Actions:      []string{"trash", "re-associate", "ignore"},
		})
	}
	return findings
}

func hashStrings(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
