package decodeverify

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/store"
)

func writeDoctorFixture(t *testing.T, dir, name string, data []byte) (string, string, string, int64, time.Time) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	partial, sz, mt, err := ComputePartialHash(p)
	if err != nil {
		t.Fatalf("ComputePartialHash(%s): %v", name, err)
	}
	full, err := ComputeFullHash(p)
	if err != nil {
		t.Fatalf("ComputeFullHash(%s): %v", name, err)
	}
	return p, partial, full, sz, mt
}

func TestLibraryDoctorTieredBudgetsAndHonestCoverage(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	// Build 10 files (10 KiB each = 100 KiB total). With Tier2PeriodDays=5,
	// window budget is 20 KiB (2 files). 6 files are never-baselined and 4 are
	// already-baselined (old verification). Baseline share cap (50% = 10 KiB)
	// guarantees at least 1 already-baselined file is re-verified in the window.
	var files []*DoctorFile
	for i := 0; i < 10; i++ {
		payload := make([]byte, 10*1024)
		payload[0] = byte(i + 1)
		p, partial, full, sz, mt := writeDoctorFixture(t, dir, filepath.Base(string(rune('a'+i)))+".mkv", payload)
		df := &DoctorFile{
			MediaID:            store.MediaID("m-" + string(rune('a'+i))),
			LibraryID:          "lib-1",
			HomeNodeID:         "node-home",
			Path:               p,
			MountHealthy:       true,
			Container:          "mkv",
			SizeBytes:          sz,
			ModTime:            mt,
			ContentFingerprint: "fp-" + string(rune('a'+i)),
			PartialHash:        partial,
		}
		if i >= 6 {
			df.FullHash = full
			df.LastTier2VerifiedAt = now.Add(-100 * 24 * time.Hour)
		}
		files = append(files, df)
	}

	// On a constrained box with an active transcode, verification suspends
	// cleanly and reports 0% verified (HealthStateUnverified, never "healthy").
	gov := governor.New()
	lease := gov.BeginTranscode()
	suspended, err := RunLibraryDoctor(context.Background(), DoctorInput{
		LibraryID: "lib-1",
		Now:       now,
		Budgets:   DoctorBudgets{Tier1PeriodDays: 5, Tier2PeriodDays: 5, ConstrainedBox: true},
		Governor:  gov,
		Files:     files,
	})
	if err != nil {
		t.Fatalf("RunLibraryDoctor(suspended): %v", err)
	}
	if !suspended.Tier1.SuspendedByPlayback || !suspended.Tier2.SuspendedByPlayback {
		t.Fatalf("expected both tiers suspended by active transcode: t1=%+v t2=%+v", suspended.Tier1, suspended.Tier2)
	}
	if suspended.Tier2.CoverageFraction != 0 || suspended.HeadlineState != HealthStateUnverified {
		t.Fatalf("unverified library reported coverage=%v state=%q, want 0 / unverified", suspended.Tier2.CoverageFraction, suspended.HeadlineState)
	}
	lease.Release()

	// Next window with playback idle: budget does NOT roll forward (still 20 KiB),
	// produces honest partial coverage (20%), and re-verifies at least one
	// already-baselined file despite 6 never-baselined files queued.
	report, err := RunLibraryDoctor(context.Background(), DoctorInput{
		LibraryID: "lib-1",
		Now:       now,
		Budgets:   DoctorBudgets{Tier1PeriodDays: 5, Tier2PeriodDays: 5, ConstrainedBox: true},
		Governor:  gov,
		Files:     files,
	})
	if err != nil {
		t.Fatalf("RunLibraryDoctor(window): %v", err)
	}
	if report.Tier2.WindowBudget != 20*1024 {
		t.Fatalf("Tier2.WindowBudget = %d, want %d", report.Tier2.WindowBudget, 20*1024)
	}
	if report.Tier2.FilesProcessed != 2 {
		t.Fatalf("Tier2.FilesProcessed = %d, want 2", report.Tier2.FilesProcessed)
	}
	if report.Tier2.CoverageFraction <= 0 || report.Tier2.CoverageFraction >= 1 {
		t.Fatalf("Tier2.CoverageFraction = %v, want partial coverage in (0, 1)", report.Tier2.CoverageFraction)
	}
	// Verify baseline share cap prevented starving already-baselined files.
	reverifiedOld := 0
	for i := 6; i < 10; i++ {
		if files[i].LastTier2VerifiedAt.Equal(now) {
			reverifiedOld++
		}
	}
	if reverifiedOld == 0 {
		t.Fatal("never-baselined files starved re-verification of already-baselined files")
	}
}

func TestLibraryDoctorSuccessionAwareBitrotClassification(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	pRot, partRot, fullRot, szRot, mtRot := writeDoctorFixture(t, dir, "rot.mkv", []byte("original-rot-bytes"))
	pSucc, partSucc, fullSucc, szSucc, mtSucc := writeDoctorFixture(t, dir, "succ.mkv", []byte("original-succ-bytes"))
	pInt, partInt, fullInt, szInt, mtInt := writeDoctorFixture(t, dir, "interrupted.mkv", []byte("original-int-bytes"))

	// Mutate both rot.mkv and succ.mkv on disk.
	if err := os.WriteFile(pRot, []byte("corrupted-rot-bytes!"), 0o600); err != nil {
		t.Fatalf("mutate rot: %v", err)
	}
	if err := os.WriteFile(pSucc, []byte("sanctioned-reencode!"), 0o600); err != nil {
		t.Fatalf("mutate succ: %v", err)
	}
	newFullSucc, err := ComputeFullHash(pSucc)
	if err != nil {
		t.Fatalf("hash succ: %v", err)
	}

	rotFile := &DoctorFile{
		MediaID: "m-rot", LibraryID: "lib-1", HomeNodeID: "node-1", Path: pRot, MountHealthy: true,
		SizeBytes: szRot, ModTime: mtRot, ContentFingerprint: "fp-rot", PartialHash: partRot, FullHash: fullRot,
	}
	succFile := &DoctorFile{
		MediaID: "m-succ", LibraryID: "lib-1", HomeNodeID: "node-1", Path: pSucc, MountHealthy: true,
		SizeBytes: szSucc, ModTime: mtSucc, ContentFingerprint: "fp-succ", PartialHash: partSucc, FullHash: fullSucc,
	}
	intFile := &DoctorFile{
		MediaID: "m-int", LibraryID: "lib-1", HomeNodeID: "node-1", Path: pInt, MountHealthy: true,
		SizeBytes: szInt, ModTime: mtInt, ContentFingerprint: "fp-int", PartialHash: partInt, FullHash: fullInt,
	}

	report, err := RunLibraryDoctor(context.Background(), DoctorInput{
		LibraryID: "lib-1",
		Now:       now,
		Budgets:   DoctorBudgets{Tier1PeriodDays: 1, Tier2PeriodDays: 1},
		Files:     []*DoctorFile{rotFile, succFile, intFile},
		Trail: MutationTrail{
			SuccessionEdges:       map[string]string{fullSucc: newFullSucc},
			InterruptedWriteBacks: map[string]bool{pInt: true},
		},
	})
	if err != nil {
		t.Fatalf("RunLibraryDoctor: %v", err)
	}

	var sawBitrot, sawInterrupted bool
	for _, f := range report.Findings {
		switch f.Code {
		case "bitrot-mismatch":
			sawBitrot = true
			if f.Severity != SeverityCritical {
				t.Fatalf("bitrot severity = %q, want critical", f.Severity)
			}
		case "interrupted-writeback":
			sawInterrupted = true
			if f.Severity != SeverityWarning {
				t.Fatalf("interrupted-writeback severity = %q, want warning", f.Severity)
			}
		}
	}
	if !sawBitrot || !sawInterrupted {
		t.Fatalf("findings = %+v, want bitrot-mismatch and interrupted-writeback", report.Findings)
	}
	if !rotFile.IntegritySuspect {
		t.Fatal("rotFile must be flagged IntegritySuspect")
	}
	if succFile.IntegritySuspect || succFile.FullHash != newFullSucc {
		t.Fatalf("sanctioned mutation was not re-baselined cleanly: suspect=%v hash=%q", succFile.IntegritySuspect, succFile.FullHash)
	}

	// Idempotent re-evaluation: late-arriving write-back commit clears the
	// bitrot flag on rotFile automatically on the next pass.
	newFullRot, err := ComputeFullHash(pRot)
	if err != nil {
		t.Fatalf("hash rot: %v", err)
	}
	recheck, err := RunLibraryDoctor(context.Background(), DoctorInput{
		LibraryID: "lib-1",
		Now:       now.Add(time.Hour),
		Budgets:   DoctorBudgets{Tier1PeriodDays: 1, Tier2PeriodDays: 1},
		Files:     []*DoctorFile{rotFile},
		Trail:     MutationTrail{CommittedWriteBacks: map[string]string{pRot: newFullRot}},
	})
	if err != nil {
		t.Fatalf("recheck: %v", err)
	}
	if len(recheck.Findings) != 0 || rotFile.IntegritySuspect {
		t.Fatalf("late trail evidence failed to clear bitrot: findings=%+v suspect=%v", recheck.Findings, rotFile.IntegritySuspect)
	}
}

type stubDoctorVerifier struct {
	brokenPaths map[string]bool
}

func (v stubDoctorVerifier) DecodeVerify(_ context.Context, src string, _ int) (bool, error) {
	return v.brokenPaths[src], nil
}

func TestLibraryDoctorDecodeProbeSampleBudgeting(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	var files []*DoctorFile
	containers := []string{"mkv", "mp4", "flac"}
	for i := 0; i < 6; i++ {
		c := containers[i%len(containers)]
		p, part, full, sz, mt := writeDoctorFixture(t, dir, filepath.Base(string(rune('a'+i)))+"."+c, []byte("media-data"))
		files = append(files, &DoctorFile{
			MediaID: store.MediaID("m-" + string(rune('a'+i))), LibraryID: "lib-1", HomeNodeID: "node-1",
			Path: p, MountHealthy: true, Container: c, SizeBytes: sz, ModTime: mt,
			ContentFingerprint: "fp-" + string(rune('a'+i)), PartialHash: part, FullHash: full,
			LastTier1VerifiedAt: now, LastTier2VerifiedAt: now, DurationSeconds: 600,
		})
	}

	// Default off: decode probe runs zero files.
	offReport, err := RunLibraryDoctor(context.Background(), DoctorInput{
		LibraryID: "lib-1", Now: now, Files: files, Verifier: stubDoctorVerifier{},
	})
	if err != nil || offReport.DecodeProbed != 0 {
		t.Fatalf("opt-in off probed %d files (err=%v), want 0", offReport.DecodeProbed, err)
	}

	// Opt-in on: samples at least 1 file per distinct container (3 files > 1% of 6).
	onReport, err := RunLibraryDoctor(context.Background(), DoctorInput{
		LibraryID: "lib-1",
		Now:       now,
		Budgets:   DoctorBudgets{DecodeProbeOptIn: true},
		Files:     files,
		Verifier:  stubDoctorVerifier{brokenPaths: map[string]bool{files[0].Path: true}},
	})
	if err != nil {
		t.Fatalf("opt-in decode probe: %v", err)
	}
	if onReport.DecodeProbed != 3 {
		t.Fatalf("DecodeProbed = %d, want 3 (1 per container)", onReport.DecodeProbed)
	}
	if !files[0].IntegritySuspect {
		t.Fatal("failed decode-probe file must join IntegritySuspect set")
	}
	if len(onReport.Findings) != 1 || onReport.Findings[0].Kind != FindingKindDecode {
		t.Fatalf("findings = %+v, want 1 decode finding", onReport.Findings)
	}
}

func TestLibraryDoctorCompletenessAndAppStoreSuppression(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	// No manifests -> zero findings (degrades to silence).
	silent, err := RunLibraryDoctor(context.Background(), DoctorInput{LibraryID: "lib-1", Now: now})
	if err != nil || len(silent.Findings) != 0 {
		t.Fatalf("no manifests produced %+v (err=%v), want 0 findings", silent.Findings, err)
	}

	// Ordered container + unordered collection manifests -> domain-agnostic findings.
	report, err := RunLibraryDoctor(context.Background(), DoctorInput{
		LibraryID: "lib-1",
		Now:       now,
		Manifests: []ContainerManifest{
			{
				ContainerID:      "container-3",
				Ordered:          true,
				ExpectedOrdinals: []int{1, 2, 3, 4, 5},
				PresentOrdinals:  []int{1, 2, 5},
			},
			{
				ContainerID:     "collection-9",
				Ordered:         false,
				ExpectedMembers: []string{"item-a", "item-b", "item-c"},
				PresentMembers:  []string{"item-a"},
			},
		},
	})
	if err != nil {
		t.Fatalf("RunLibraryDoctor: %v", err)
	}
	if len(report.Findings) != 2 {
		t.Fatalf("completeness findings = %d, want 2", len(report.Findings))
	}

	// App Store client class strips completeness findings AND recomputes counts.
	appStore := FilterReportForClient(report, ClientClassAppStore)
	if len(appStore.Findings) != 0 || appStore.SeverityCounts[SeverityInfo] != 0 {
		t.Fatalf("App Store report leaked completeness findings: %+v", appStore)
	}
}

func TestLibraryDoctorDuplicatesVersionsLiterateAndSuspectGuard(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	files := []*DoctorFile{
		// Exact duplicate on same home node.
		{MediaID: "m-e1", HomeNodeID: "node-a", Path: "/lib/exact1.mkv", ContentFingerprint: "fp-exact", LinkCount: 1, VideoHeight: 1080, VideoCodec: "hevc"},
		{MediaID: "m-e2", HomeNodeID: "node-a", Path: "/lib/exact2.mkv", ContentFingerprint: "fp-exact", LinkCount: 1, VideoHeight: 1080, VideoCodec: "hevc"},
		// Cross-node same fingerprint: must NEVER form a duplicate candidate (ADR-0123).
		{MediaID: "m-cn1", HomeNodeID: "node-a", Path: "/lib/remote.mkv", ContentFingerprint: "fp-cross", LinkCount: 1},
		{MediaID: "m-cn2", HomeNodeID: "node-b", Path: "/lib/remote.mkv", ContentFingerprint: "fp-cross", LinkCount: 1},
		// Hardlinked pair: shared-storage info fact, not reclaimable duplicate.
		{MediaID: "m-hl1", HomeNodeID: "node-a", Path: "/lib/seed.mkv", ContentFingerprint: "fp-hl", LinkCount: 2},
		{MediaID: "m-hl2", HomeNodeID: "node-a", Path: "/lib/watch.mkv", ContentFingerprint: "fp-hl", LinkCount: 2},
		// Versions-literate pair (4K DV vs 1080p SDR): keep-as-version, not waste.
		{MediaID: "m-v1", HomeNodeID: "node-a", WorkKey: "work-ver", Path: "/lib/4k.mkv", ContentFingerprint: "fp-v1", VideoHeight: 2160, HDRFormat: "dolby-vision"},
		{MediaID: "m-v2", HomeNodeID: "node-a", WorkKey: "work-ver", Path: "/lib/1080.mkv", ContentFingerprint: "fp-v2", VideoHeight: 1080, HDRFormat: "sdr"},
		// Same-class identity duplicate where higher-bitrate file is IntegritySuspect:
		// verified sibling MUST outrank suspect file!
		{MediaID: "m-d1", HomeNodeID: "node-a", WorkKey: "work-dup", Path: "/lib/suspect-hi.mkv", ContentFingerprint: "fp-d1", VideoHeight: 1080, VideoCodec: "hevc", BitrateBPS: 20_000_000, IntegritySuspect: true},
		{MediaID: "m-d2", HomeNodeID: "node-a", WorkKey: "work-dup", Path: "/lib/verified-lo.mkv", ContentFingerprint: "fp-d2", VideoHeight: 1080, VideoCodec: "h264", BitrateBPS: 8_000_000, IntegritySuspect: false},
	}

	findings := evaluateDuplicates(files)
	byCode := map[string]Finding{}
	for _, f := range findings {
		byCode[f.Code] = f
	}
	if _, ok := byCode["exact-duplicate"]; !ok {
		t.Fatal("missing exact-duplicate finding")
	}
	if _, ok := byCode["shared-hardlink"]; !ok {
		t.Fatal("missing shared-hardlink info finding")
	}
	if _, ok := byCode["keep-as-version"]; !ok {
		t.Fatal("missing keep-as-version finding for 4K DV + 1080p SDR pair")
	}
	idDup, ok := byCode["identity-duplicate"]
	if !ok {
		t.Fatal("missing identity-duplicate finding")
	}
	if len(idDup.DuplicateGroup) != 2 || idDup.DuplicateGroup[0].Path != "/lib/verified-lo.mkv" || idDup.DuplicateGroup[0].Recommendation != "keep" {
		t.Fatalf("verified sibling did not outrank integrity-suspect file: %+v", idDup.DuplicateGroup)
	}
	if !RequiresSuspectKeepConfirmation(idDup.DuplicateGroup, map[string]bool{"/lib/suspect-hi.mkv": true}) {
		t.Fatal("keeping suspect while trashing verified sibling must require blocking confirmation")
	}
	if RequiresSuspectKeepConfirmation(idDup.DuplicateGroup, map[string]bool{"/lib/verified-lo.mkv": true}) {
		t.Fatal("keeping verified sibling should not require suspect confirmation")
	}
	// Ensure cross-node pair did not produce any finding.
	for _, f := range findings {
		if f.Identity == "duplicate:exact:node-a:fp-cross" || f.Identity == "duplicate:exact:node-b:fp-cross" {
			t.Fatalf("cross-node fingerprint wrongly emitted finding: %+v", f)
		}
	}
	_ = now
}

func TestLibraryDoctorHygieneAndPersistedDispositions(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	missingOld := now.Add(-48 * time.Hour)

	files := []*DoctorFile{
		{MediaID: "m-h", Path: "/mnt/a/missing1.mkv", ContentFingerprint: "fp-m1", MissingSince: &missingOld, MountHealthy: true, MountRoot: "/mnt/a"},
		{MediaID: "m-v", Path: "/mnt/b/missing2.mkv", ContentFingerprint: "fp-m2", MissingSince: &missingOld, MountHealthy: false, MountRoot: "/mnt/b"},
	}
	sidecars := []SidecarEntry{
		{Path: "/mnt/a/orphan.srt", CompanionMediaPath: "/mnt/a/gone.mkv"},
		{Path: "/mnt/a/registered.srt", CompanionMediaPath: "/mnt/a/gone.mkv", Registered: true, HasProvenance: true},
		{Path: "/mnt/a/preview.webp", CompanionMediaPath: "/mnt/a/gone.mkv", GeneratedAsset: true},
	}

	disps := NewDispositionStore()
	history := NewReportHistory(2)

	r1, err := RunLibraryDoctor(context.Background(), DoctorInput{
		LibraryID: "lib-1", Now: now, Files: files, Sidecars: sidecars, Dispositions: disps,
	})
	if err != nil {
		t.Fatalf("r1: %v", err)
	}
	if len(r1.Findings) != 3 {
		t.Fatalf("r1 findings = %d (%+v), want 3 (2 dangling + 1 unregistered orphan)", len(r1.Findings), r1.Findings)
	}

	// Ignore the orphan finding, then prune report history beyond retention limit.
	var orphan Finding
	for _, f := range r1.Findings {
		if f.Code == "orphaned-sidecar" {
			orphan = f
		}
	}
	disps.Set(orphan.Identity, DispositionIgnore, orphan.EvidenceHash, now)
	history.Append(r1)
	history.Append(r1)
	history.Append(r1)
	if len(history.Reports()) != 2 {
		t.Fatalf("history len = %d, want bounded retention 2", len(history.Reports()))
	}

	// Re-scan with unchanged evidence: ignored finding stays suppressed even after
	// report history pruned r1.
	r2, err := RunLibraryDoctor(context.Background(), DoctorInput{
		LibraryID: "lib-1", Now: now.Add(time.Hour), Files: files, Sidecars: sidecars, Dispositions: disps,
	})
	if err != nil {
		t.Fatalf("r2: %v", err)
	}
	if r2.IgnoredCount != 1 || len(r2.Findings) != 2 {
		t.Fatalf("r2 ignored=%d findings=%d, want 1 / 2", r2.IgnoredCount, len(r2.Findings))
	}

	// Change underlying evidence on the orphan (different companion path) ->
	// disposition invalidates and finding resurfaces.
	sidecars[0].CompanionMediaPath = "/mnt/a/other-gone.mkv"
	r3, err := RunLibraryDoctor(context.Background(), DoctorInput{
		LibraryID: "lib-1", Now: now.Add(2 * time.Hour), Files: files, Sidecars: sidecars, Dispositions: disps,
	})
	if err != nil {
		t.Fatalf("r3: %v", err)
	}
	if r3.IgnoredCount != 0 || len(r3.Findings) != 3 {
		t.Fatalf("changed evidence failed to resurface ignored finding: ignored=%d findings=%d", r3.IgnoredCount, len(r3.Findings))
	}
}
