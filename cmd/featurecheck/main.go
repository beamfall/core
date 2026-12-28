// Command featurecheck is the feature-coverage ledger. It cross-references the
// feature registry (testing/features.yaml) against the `feature:<id>` markers
// declared by test sources across the repos, and reports the (feature x target)
// matrix: which features are proven on which devices/surfaces.
//
// It mirrors the completeness philosophy of internal/conformance TestArch
// (no route escapes the reveal registry) and TestEveryRouteRegistered — here,
// no feature escapes the test matrix. v1 is report-only; `-strict` exits
// non-zero when an applicable cell whose target root is present has no proof.
// `-strict-areas` applies the same rule only to comma-separated feature areas.
//
//	go run ./cmd/featurecheck                              # report
//	go run ./cmd/featurecheck -strict                      # global gate
//	go run ./cmd/featurecheck -strict-areas console,workflow # area gate
//
// Markers: put `feature:<id>` in a test (Go: a comment; Swift/Kotlin/JS: a
// comment or the test name). Only test sources count. A proof credits a
// surface only when it is attributable to it (ADR-0213 section 3): a scoped
// marker `feature:<id>@tvos,ipad` names its surfaces, a test under a
// surface-only directory (the tvOS app's tests, app-mobile) credits that
// surface, and any test in a single-surface root credits it. A plain marker in
// a test shared by a multi-surface repo proves no surface; it is listed as
// SHARED-ONLY until it is scoped or moved (CORE-2610).
//
// Surface decisions (ADR-0237): every (feature x surface) cell, where a surface
// is any target but `server`, is supported (in `applies` and proven), planned
// (in `applies`, not yet proven), unsupported (an `unsupported:` reason) or
// undecided (none of these). A feature may also name the ticket that tracks a
// planned cell (`tickets:`), the release a surface ships it from (`release:`),
// and the distribution channels that carry it (`distributions:`). Platform
// applicability never implies App Store, Google Play or direct availability.
// The ratchet caps undecided and unticketed cells per surface.
//
//	go run ./cmd/featurecheck -release 1.0                 # release feature gate (strict)
//	go run ./cmd/featurecheck -release 1.0 -report         # progress per surface, exit 0
//	go run ./cmd/featurecheck -release 1.0 -json           # the same data as JSON
//	go run ./cmd/featurecheck -gaps                        # unticketed planned cells
//
// Release progress: `-report` and `-json` describe how far each surface is
// from the release without failing on unproven cells. The ratchet file's
// optional `release` section holds a per-surface floor of proven release cells
// and a ceiling on unticketed missing ones, checked by `-ratchet`;
// `-record-release-ratchet FILE` rewrites that section from the measured counts
// and only ever runs when asked. `make release-progress`, `make
// release-feature-gate` and `make release-ratchet-record` wrap these.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	registryPath               = "testing/features.yaml"
	matrixProfile              = "taskman-feature-matrix/0"
	incompleteMatrixDiagPrefix = "featurecheck: incomplete matrix export; absent scan roots: "
)

// serverTarget is the core itself. It is a proof target but not a surface:
// surface decisions (unsupported, tickets, release) never name it.
const serverTarget = "server"

// decisionBlocks are the per-feature `surface: value` block fields.
var decisionBlocks = []string{"unsupported", "tickets", "release", "distributions"}

var distributionChannels = map[string]bool{
	"app-store":   true,
	"direct":      true,
	"google-play": true,
	"web":         true,
}

var (
	registryHeaderRE  = regexp.MustCompile(`^(?:schemaVersion:.*|features:(?:[ \t]+#.*)?)$`)
	registryListKeyRE = regexp.MustCompile(`^(targets|fullParity)[ \t]*:`)
	registryListRE    = regexp.MustCompile(`^(targets|fullParity):[ \t]+(\[[ \t]*(?:[a-z0-9]+(?:[ \t]*,[ \t]*[a-z0-9]+)*)?[ \t]*\])(?:[ \t]+#.*)?$`)
	registryIDRE      = regexp.MustCompile(`^  - id:[ \t]+([a-z0-9]+(?:-[a-z0-9]+)*)(?:[ \t]+#.*)?$`)
	ticketRE          = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]+$`)
	releaseRE         = regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+)?$`)
	ownerDecisionRE   = regexp.MustCompile(`\(owner [0-9]{4}-[0-9]{2}-[0-9]{2}\)`)
)

type feature struct {
	id      string
	area    string
	summary string
	adr     []string
	applies []string
	status  string
	// unsupported, tickets, release and distributions map a surface to its
	// reason, ticket ID, first release or one-line distribution-channel list.
	// Nil when the block is absent.
	unsupported   map[string]string
	tickets       map[string]string
	release       map[string]string
	distributions map[string]string
	// graphql lists the schema-manifest GraphQL fields this feature owns.
	graphql []string
}

func (f *feature) block(name string) *map[string]string {
	switch name {
	case "unsupported":
		return &f.unsupported
	case "tickets":
		return &f.tickets
	case "release":
		return &f.release
	default:
		return &f.distributions
	}
}

// decisionTally counts one surface's cells by decision state. Unticketed
// counts planned cells on an assessable surface that name no ticket.
type decisionTally struct {
	Supported   int
	Planned     int
	Unsupported int
	Undecided   int
	Unticketed  int
}

type targetTally struct {
	Applicable   int
	Proven       int
	Missing      int
	Unassessable int
}

type ratchetFile struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Targets       map[string]ratchetTarget `json:"targets"`
	Release       *releaseRatchet          `json:"release,omitempty"`
	// MaxUnmappedFields caps GraphQL fields with no feature row (CORE-2611).
	MaxUnmappedFields *int `json:"maxUnmappedFields,omitempty"`
}

type ratchetTarget struct {
	MinProven     int  `json:"minProven"`
	MaxUndecided  *int `json:"maxUndecided,omitempty"`
	MaxUnticketed *int `json:"maxUnticketed,omitempty"`
}

// scanJob maps a source root + file extension to the targets a marker there
// credits. A root that does not exist on disk credits nothing. A target is
// assessable when some root crediting it exists and no required root for it
// is absent. Only test sources count (isTestSource), and build and dependency
// trees are skipped (skipDirs).
//
// requiredUnless marks a root the targets need: when it is absent they are
// unassessable, unless the requiredUnless path exists, which means the code it
// would hold still lives in an older layout another job scans. The closed
// iPhone, iPad and tvOS apps move from beamfall-apple to beamfall-apple-mobile-tv
// with CORE-1066; until then beamfall-apple still holds them.
//
// surfaces lists the surface-only directories of a multi-surface root (see
// creditTargets): a proof under one credits that directory's surfaces alone.
//
// creditOnly marks a library root (the UI kits) whose tests prove features
// for the apps that ship it, but whose presence alone does not make its
// targets assessable: without the app repo, the surface is still unassessable.
type scanJob struct {
	dir            string
	ext            string
	targets        []string
	requiredUnless string
	surfaces       []surfaceDir
	creditOnly     bool
}

// surfaceDir credits a path component starting with prefix to targets: the
// code and tests under it run on those surfaces only.
type surfaceDir struct {
	prefix  string
	targets []string
}

// appleSurfaceDirs are the Apple app, extension and test targets that build
// for one platform family. Everything else (BeamfallKitTests, the UI kits) is
// shared across tvOS, iPhone, iPad and macOS.
var appleSurfaceDirs = []surfaceDir{
	{prefix: "BeamfallTV", targets: []string{"tvos"}},
	{prefix: "BeamfallTopShelf", targets: []string{"tvos"}},
	{prefix: "BeamfallMobile", targets: []string{"iphone", "ipad"}},
	{prefix: "BeamfallManager", targets: []string{"macos"}},
	{prefix: "BeamfallViewer", targets: []string{"macos"}},
	{prefix: "BeamfallDesktop", targets: []string{"macos"}},
}

// androidSurfaceDirs are the Android phone and TV app modules; app-common and
// the UI kit are shared.
var androidSurfaceDirs = []surfaceDir{
	{prefix: "app-mobile", targets: []string{"androidmobile"}},
	{prefix: "baselineprofile-mobile", targets: []string{"androidmobile"}},
	{prefix: "benchmark-mobile", targets: []string{"androidmobile"}},
	{prefix: "app-tv", targets: []string{"androidtv"}},
	{prefix: "baselineprofile-tv", targets: []string{"androidtv"}},
	{prefix: "benchmark-tv", targets: []string{"androidtv"}},
}

var scanJobs = []scanJob{
	{dir: "internal", ext: "_test.go", targets: []string{"server"}},
	{dir: "internal/web/app", ext: ".test.ts", targets: []string{"web"}},
	{dir: "internal/web/app", ext: ".test.tsx", targets: []string{"web"}},
	{dir: "internal/web/app", ext: ".spec.ts", targets: []string{"web"}},
	{dir: "internal/web/app", ext: ".spec.tsx", targets: []string{"web"}},
	// The web app lives in the sibling beamfall-web checkout. Absent, it credits nothing, so a
	// web cell with no ticket stays an open gap instead of passing (CORE-4316).
	{dir: "../beamfall-web", ext: ".test.ts", targets: []string{"web"}},
	{dir: "../beamfall-web", ext: ".test.tsx", targets: []string{"web"}},
	{dir: "../beamfall-apple", ext: ".swift", targets: []string{"tvos", "iphone", "ipad", "macos"}, surfaces: appleSurfaceDirs},
	{dir: "../beamfall-apple-mobile-tv", ext: ".swift", targets: []string{"tvos", "iphone", "ipad"}, requiredUnless: "../beamfall-apple/Apps/BeamfallMobile", surfaces: appleSurfaceDirs},
	{dir: "../beamfall-apple-ui", ext: ".swift", targets: []string{"tvos", "iphone", "ipad", "macos"}, surfaces: appleSurfaceDirs, creditOnly: true},
	{dir: "../beamfall-android", ext: ".kt", targets: []string{"androidtv", "androidmobile"}, surfaces: androidSurfaceDirs},
	{dir: "../beamfall-android-ui", ext: ".kt", targets: []string{"androidtv", "androidmobile"}, surfaces: androidSurfaceDirs, creditOnly: true},
	{dir: "../beamfall-windows", ext: ".cs", targets: []string{"windows"}},
}

// markerRE matches `feature:<id>` with an optional surface scope,
// `feature:<id>@tvos,ipad`.
var markerRE = regexp.MustCompile(`feature:([A-Za-z0-9_-]+)(?:@([a-z0-9]+(?:,[a-z0-9]+)*))?`)

var featureStatuses = map[string]bool{
	"planned": true,
	"partial": true,
	"shipped": true,
}

func main() {
	strict := flag.Bool("strict", false, "exit non-zero if any applicable, assessable cell has no proof")
	strictAreas := flag.String("strict-areas", "", "comma-separated feature areas whose applicable, assessable cells must have proof")
	ratchetPath := flag.String("ratchet", "", "JSON file of per-target minimum proven and maximum undecided/unticketed counts")
	release := flag.String("release", "", "exit non-zero unless every cell with release <= this version (X.Y) is proven")
	gaps := flag.Bool("gaps", false, "list planned, unproven cells with no ticket, by surface and area")
	report := flag.Bool("report", false, "with -release: print per-surface release progress and exit 0 even when cells are unproven")
	jsonOut := flag.Bool("json", false, "with -release: write the release progress as JSON to stdout and exit 0 even when cells are unproven")
	matrixJSON := flag.Bool("matrix-json", false, "write the feature matrix as taskman-feature-matrix/0 JSON to stdout and exit 0 even when cells are unproven or undecided")
	record := flag.String("record-release-ratchet", "", "with -release: rewrite the release section of this ratchet file from the measured counts")
	siblingsFresh := flag.Bool("siblings-fresh", false, "only check that every sibling scan root is at its GitHub main (see "+siblingsMatchEnv+"), then exit")
	allowMissing := flag.Bool("allow-missing-repos", false, "with -ratchet: skip, instead of failing, the unticketed ceiling of a surface whose sibling root is absent (core-only CI; the gate passes it for ALLOW_MISSING_NATIVE_REPOS=1 outside release mode)")
	flag.Parse()

	os.Exit(run(runOptions{
		strict:      *strict,
		strictAreas: *strictAreas,
		ratchetPath: *ratchetPath,
		release:     *release,
		gaps:        *gaps,
		report:      *report,
		jsonOut:     *jsonOut,
		matrixJSON:  *matrixJSON,
		recordPath:  *record,

		siblingsFresh: *siblingsFresh,
		allowMissing:  *allowMissing,
	}, os.Stdout, os.Stderr))
}

type runOptions struct {
	strict      bool
	strictAreas string
	ratchetPath string
	release     string
	gaps        bool
	// report, jsonOut and recordPath need release. The first two replace the
	// ledger output and make unproven release cells exit 0; recordPath rewrites
	// that ratchet file's release section. matrixJSON writes the full
	// taskman-feature-matrix/0 document and exits 0. now stamps JSON output;
	// nil is time.Now.
	report     bool
	jsonOut    bool
	matrixJSON bool
	recordPath string
	now        func() time.Time
	// siblingsFresh runs only the sibling freshness check (CORE-4842).
	siblingsFresh bool
	// allowMissing lets the ratchet skip the unticketed ceiling of a surface
	// that lost a sibling root (CORE-4787); see missingSiblingRoots.
	allowMissing bool
}

func run(options runOptions, stdout, stderr io.Writer) int {
	root := siblingsRoot()
	jobs := resolveScanJobs(scanJobs, root)
	if options.siblingsFresh {
		if options.strict || options.strictAreas != "" || options.ratchetPath != "" || options.release != "" ||
			options.gaps || options.report || options.jsonOut || options.matrixJSON || options.recordPath != "" {
			fmt.Fprintln(stderr, "featurecheck: -siblings-fresh runs alone")
			return 2
		}
		return checkSiblingFreshness(presentSiblings(scanJobs, jobs), stdout, stderr)
	}
	if options.matrixJSON && (options.ratchetPath != "" || options.strict || options.strictAreas != "" ||
		options.release != "" || options.gaps || options.jsonOut || options.report || options.recordPath != "") {
		fmt.Fprintln(stderr, "featurecheck: -matrix-json runs alone")
		return 2
	}
	targets, fullParity, features, err := parseRegistryWithMeta(registryPath)
	if err != nil {
		fmt.Fprintln(stderr, "featurecheck:", err)
		return 2
	}
	enforcedAreas, enforcedAreaNames, err := parseStrictAreas(options.strictAreas, features)
	if err != nil {
		fmt.Fprintln(stderr, "featurecheck:", err)
		return 2
	}
	if options.release != "" && !releaseRE.MatchString(options.release) {
		fmt.Fprintf(stderr, "featurecheck: -release %q is not a version (want X.Y or X.Y.Z)\n", options.release)
		return 2
	}
	if options.release == "" && (options.report || options.jsonOut || options.recordPath != "") {
		fmt.Fprintln(stderr, "featurecheck: -report, -json and -record-release-ratchet need -release X.Y")
		return 2
	}
	if options.allowMissing && options.ratchetPath == "" {
		fmt.Fprintln(stderr, "featurecheck: -allow-missing-repos only applies to -ratchet")
		return 2
	}

	if options.recordPath != "" && options.ratchetPath != "" {
		fmt.Fprintln(stderr, "featurecheck: -record-release-ratchet rewrites the ratchet, so it cannot run with -ratchet; check first, then record")
		return 2
	}

	// info carries everything but the JSON document, which owns stdout.
	info := stdout
	if options.jsonOut || options.matrixJSON {
		info = stderr
	}
	// covered[target] = set of feature ids proven for that target.
	// CORE-4842: record the commit each sibling credits from. stderr keeps
	// the ledger on stdout unchanged.
	siblings := presentSiblings(scanJobs, jobs)
	logSiblingRevisions(siblings, stderr)
	if !checkVerifiedHeads(siblings, stderr) {
		return 1
	}
	covered, shared, assessable := scanRoots(jobs, info)

	if options.matrixJSON {
		if absent := absentRoots(jobs, true); len(absent) > 0 {
			fmt.Fprintf(stderr, "%s%s\n", incompleteMatrixDiagPrefix, strings.Join(absent, ", "))
		}
		matrix := buildFeatureMatrix(targets, fullParity, features, assessable, covered, options.now)
		if err := writeFeatureMatrixJSON(stdout, matrix); err != nil {
			fmt.Fprintln(stderr, "featurecheck:", err)
			return 2
		}
		return 0
	}

	// Tally.
	var applicable, ok, miss, unassessable int
	byTarget := map[string]targetTally{}
	var missing []string
	var proven []string
	var strictAreaMissing []string
	var sharedOnly []string
	for _, f := range features {
		for _, tgt := range f.applies {
			applicable++
			tally := byTarget[tgt]
			tally.Applicable++
			switch {
			case !assessable[tgt]:
				unassessable++
				tally.Unassessable++
			case covered[tgt][f.id]:
				ok++
				tally.Proven++
				proven = append(proven, f.id+" @ "+tgt)
			default:
				miss++
				tally.Missing++
				missing = append(missing, f.id+" @ "+tgt)
				// Strict areas keep failing only on cells with no proof at
				// all: a shared-only cell is listed under SHARED-ONLY and held
				// by the ratchet until its marker is scoped (CORE-2610), so
				// surface attribution does not turn a proven area red.
				if shared[tgt][f.id] {
					sharedOnly = append(sharedOnly, f.id+" @ "+tgt)
				} else if enforcedAreas[f.area] {
					strictAreaMissing = append(strictAreaMissing, f.id+" @ "+tgt)
				}
			}
			byTarget[tgt] = tally
		}
	}

	decisions, gaps := tallyDecisions(targets, features, assessable, covered)
	progress := func(version string) releaseReport {
		return buildReleaseReport(version, targets, features, assessable, covered)
	}
	var releaseFailures []string
	var releaseRpt releaseReport
	if options.release != "" {
		releaseRpt = progress(options.release)
		releaseFailures = releaseRpt.failures()
	}
	progressOnly := options.report || options.jsonOut || options.recordPath != ""

	sort.Strings(proven)
	sort.Strings(missing)
	sort.Strings(strictAreaMissing)
	sort.Strings(sharedOnly)

	if !progressOnly {
		fmt.Fprintf(stdout, "feature-coverage ledger — %d features x %d targets\n", len(features), len(targets))
		fmt.Fprintf(stdout, "targets present: %s\n", presentList(targets, assessable))
		fmt.Fprintf(stdout, "applicable cells: %d | proven: %d | missing: %d | unassessable (target root absent): %d\n\n",
			applicable, ok, miss, unassessable)
		fmt.Fprintln(stdout, "PER-TARGET:")
		for _, tgt := range targets {
			tally := byTarget[tgt]
			state := ""
			if !assessable[tgt] {
				state = " (unassessable)"
			}
			fmt.Fprintf(stdout, "  %s%s: applicable=%d proven=%d missing=%d unassessable=%d\n",
				tgt, state, tally.Applicable, tally.Proven, tally.Missing, tally.Unassessable)
		}
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "PER-SURFACE DECISIONS:")
		for _, tgt := range targets {
			if tgt == serverTarget {
				continue
			}
			d := decisions[tgt]
			state := ""
			if !assessable[tgt] {
				state = " (unassessable)"
			}
			fmt.Fprintf(stdout, "  %s%s: supported=%d planned=%d unsupported=%d undecided=%d unticketed=%d\n",
				tgt, state, d.Supported, d.Planned, d.Unsupported, d.Undecided, d.Unticketed)
		}
		fmt.Fprintln(stdout)

		if len(proven) > 0 {
			fmt.Fprintf(stdout, "PROVEN (%d):\n", len(proven))
			for _, p := range proven {
				fmt.Fprintf(stdout, "  ok  %s\n", p)
			}
			fmt.Fprintln(stdout)
		}
		fmt.Fprintf(stdout, "MISSING (%d applicable, assessable cells with no proof):\n", len(missing))
		for _, m := range missing {
			fmt.Fprintf(stdout, "  --  %s\n", m)
		}
		if len(sharedOnly) > 0 {
			fmt.Fprintf(stdout, "\nSHARED-ONLY (%d missing cell(s) proven only by a test shared across surfaces; scope the marker as feature:<id>@<surface> or move the test under the surface):\n", len(sharedOnly))
			for _, m := range sharedOnly {
				fmt.Fprintf(stdout, "  ~~  %s\n", m)
			}
		}
		if options.gaps {
			printGaps(stdout, targets, gaps)
		}

	}
	switch {
	case options.jsonOut:
		if err := writeReleaseJSON(stdout, stamped(releaseRpt, options.now)); err != nil {
			fmt.Fprintln(stderr, "featurecheck:", err)
			return 2
		}
	case progressOnly:
		printReleaseReport(stdout, releaseRpt)
	}
	if options.recordPath != "" {
		if err := recordReleaseRatchet(options.recordPath, targets, releaseRpt); err != nil {
			fmt.Fprintln(stderr, "featurecheck:", err)
			return 1
		}
		fmt.Fprintf(info, "\nrecorded the release %s ratchet in %s\n", options.release, options.recordPath)
	}

	if options.strict && miss > 0 {
		fmt.Fprintf(stderr, "\nfeaturecheck: %d uncovered cell(s) — strict mode failing\n", miss)
		return 1
	}
	failed := false
	if options.ratchetPath != "" {
		missingRoots := missingSiblingRoots(jobs, assessable)
		if err := checkRatchet(options.ratchetPath, features, targets, assessable, missingRoots, options.allowMissing, byTarget, decisions, progress, info); err != nil {
			fmt.Fprintln(stderr, "\nfeaturecheck:", err)
			if absent := absentRoots(jobs, false); len(absent) > 0 {
				// CORE-4736: an isolated checkout without its siblings fails here
				// with counts alone; name the roots that credited nothing.
				fmt.Fprintf(stderr, "featurecheck: these scan roots are absent and credited nothing: %s\n"+
					"  check them out under %s, or set %s to a layout that has them\n",
					strings.Join(absent, ", "), root, siblingsRootEnv)
			}
			failed = true
		}
	}
	if len(strictAreaMissing) > 0 {
		fmt.Fprintf(stderr, "\nfeaturecheck: %d uncovered cell(s) in strict area(s) %s — strict area mode failing:\n  %s\n",
			len(strictAreaMissing), strings.Join(enforcedAreaNames, ", "), strings.Join(strictAreaMissing, "\n  "))
		failed = true
	}
	if len(releaseFailures) > 0 && !progressOnly {
		fmt.Fprintf(stderr, "\nfeaturecheck: %d cell(s) targeted at release <= %s are not proven — release gate failing:\n  %s\n",
			len(releaseFailures), options.release, strings.Join(releaseFailures, "\n  "))
		failed = true
	}
	if failed {
		return 1
	}
	return 0
}

// featureMatrix is the `taskman-feature-matrix/0` JSON document written by
// `-matrix-json`.
type featureMatrix struct {
	Profile    string               `json:"profile"`
	SyncedAt   string               `json:"syncedAt"`
	Source     string               `json:"source"`
	Targets    []string             `json:"targets"`
	FullParity []string             `json:"fullParity"`
	Features   []featureMatrixEntry `json:"features"`
}

type featureMatrixEntry struct {
	FeatureID string                       `json:"featureId"`
	Area      string                       `json:"area"`
	Summary   string                       `json:"summary"`
	ADR       []string                     `json:"adr"`
	Status    string                       `json:"status"`
	Surfaces  map[string]featureMatrixCell `json:"surfaces"`
}

type featureMatrixCell struct {
	State         string   `json:"state"`
	Reason        string   `json:"reason,omitempty"`
	TicketID      string   `json:"ticketId,omitempty"`
	Release       string   `json:"release,omitempty"`
	Distributions []string `json:"distributions,omitempty"`
}

// buildFeatureMatrix exports the full feature x target matrix matching
// tallyDecisions' cell classification 1-to-1.
func buildFeatureMatrix(targets, fullParity []string, features []feature, assessable map[string]bool, covered map[string]map[string]bool, now func() time.Time) featureMatrix {
	if now == nil {
		now = time.Now
	}
	tgts := make([]string, len(targets))
	copy(tgts, targets)
	parity := make([]string, len(fullParity))
	copy(parity, fullParity)
	entries := make([]featureMatrixEntry, 0, len(features))
	for _, f := range features {
		applies := stringSet(f.applies)
		adr := make([]string, 0, len(f.adr))
		for _, a := range f.adr {
			adr = append(adr, unquote(a))
		}
		surfaces := make(map[string]featureMatrixCell, len(targets))
		for _, tgt := range targets {
			var cell featureMatrixCell
			switch {
			case applies[tgt] && assessable[tgt] && covered[tgt][f.id]:
				cell.State = "supported"
			case applies[tgt]:
				cell.State = "planned"
			case tgt != serverTarget && f.unsupported[tgt] != "":
				cell.State = "unsupported"
				cell.Reason = f.unsupported[tgt]
			default:
				cell.State = "undecided"
			}
			if ticket := f.tickets[tgt]; ticket != "" {
				cell.TicketID = ticket
			}
			if rel := f.release[tgt]; rel != "" {
				cell.Release = rel
			}
			if dist := f.distributions[tgt]; dist != "" {
				if channels := parseFlowList(dist); len(channels) > 0 {
					cell.Distributions = channels
				}
			}
			surfaces[tgt] = cell
		}
		entries = append(entries, featureMatrixEntry{
			FeatureID: f.id,
			Area:      f.area,
			Summary:   unquote(stripComment(f.summary)),
			ADR:       adr,
			Status:    f.status,
			Surfaces:  surfaces,
		})
	}
	return featureMatrix{
		Profile:    matrixProfile,
		SyncedAt:   now().UTC().Format(time.RFC3339),
		Source:     registryPath,
		Targets:    tgts,
		FullParity: parity,
		Features:   entries,
	}
}

func writeFeatureMatrixJSON(w io.Writer, matrix featureMatrix) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(matrix); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// tallyDecisions classifies every (feature x surface) cell and collects the
// unticketed planned cells as gaps[surface][area] = feature ids.
func tallyDecisions(targets []string, features []feature, assessable map[string]bool, covered map[string]map[string]bool) (map[string]decisionTally, map[string]map[string][]string) {
	decisions := map[string]decisionTally{}
	gaps := map[string]map[string][]string{}
	for _, f := range features {
		applies := stringSet(f.applies)
		for _, tgt := range targets {
			if tgt == serverTarget {
				continue
			}
			d := decisions[tgt]
			switch {
			case applies[tgt] && assessable[tgt] && covered[tgt][f.id]:
				d.Supported++
			case applies[tgt]:
				d.Planned++
				if assessable[tgt] && f.tickets[tgt] == "" {
					d.Unticketed++
					if gaps[tgt] == nil {
						gaps[tgt] = map[string][]string{}
					}
					gaps[tgt][f.area] = append(gaps[tgt][f.area], f.id)
				}
			case f.unsupported[tgt] != "":
				d.Unsupported++
			default:
				d.Undecided++
			}
			decisions[tgt] = d
		}
	}
	return decisions, gaps
}

func printGaps(stdout io.Writer, targets []string, gaps map[string]map[string][]string) {
	total := 0
	for _, areas := range gaps {
		for _, ids := range areas {
			total += len(ids)
		}
	}
	fmt.Fprintf(stdout, "\nGAPS (%d planned, unproven cell(s) with no ticket, by surface/area):\n", total)
	for _, tgt := range targets {
		var areas []string
		for area := range gaps[tgt] {
			areas = append(areas, area)
		}
		sort.Strings(areas)
		for _, area := range areas {
			ids := gaps[tgt][area]
			sort.Strings(ids)
			fmt.Fprintf(stdout, "  %s/%s (%d): %s\n", tgt, area, len(ids), strings.Join(ids, ", "))
		}
	}
}

// compareVersions compares two dotted versions already validated by
// releaseRE; a missing component counts as zero.
func compareVersions(a, b string) int {
	left, right := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(left) || i < len(right); i++ {
		var l, r int
		if i < len(left) {
			l, _ = strconv.Atoi(left[i])
		}
		if i < len(right) {
			r, _ = strconv.Atoi(right[i])
		}
		if l != r {
			if l < r {
				return -1
			}
			return 1
		}
	}
	return 0
}

func parseStrictAreas(value string, features []feature) (map[string]bool, []string, error) {
	valid := map[string]bool{}
	for _, f := range features {
		if f.area != "" {
			valid[f.area] = true
		}
	}
	var validNames []string
	for area := range valid {
		validNames = append(validNames, area)
	}
	sort.Strings(validNames)

	enforced := map[string]bool{}
	var unknown []string
	for _, raw := range strings.Split(value, ",") {
		area := strings.TrimSpace(raw)
		if area == "" || enforced[area] {
			continue
		}
		if !valid[area] {
			unknown = append(unknown, area)
			continue
		}
		enforced[area] = true
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, nil, fmt.Errorf("unknown strict area(s) %q; valid areas: %s",
			strings.Join(unknown, ", "), strings.Join(validNames, ", "))
	}

	var enforcedNames []string
	for area := range enforced {
		enforcedNames = append(enforcedNames, area)
	}
	sort.Strings(enforcedNames)
	return enforced, enforcedNames, nil
}

// checkRatchet compares the measured counts with the ratchet file. missingRoots
// names, per assessable surface, the sibling roots that were absent (see
// missingSiblingRoots): their proofs were never counted, so an unticketed count
// above the ceiling there is a missing checkout, not a regression. It fails as
// one, or is skipped when allowMissing is set.
func checkRatchet(path string, features []feature, targets []string, assessable map[string]bool, missingRoots map[string][]string, allowMissing bool, byTarget map[string]targetTally, decisions map[string]decisionTally, progress func(string) releaseReport, stdout io.Writer) error {
	data, err := os.ReadFile(path) //nolint:gosec // ratchet path from the developer tool's command line
	if err != nil {
		return fmt.Errorf("reading ratchet: %w", err)
	}
	var ratchet ratchetFile
	if err := json.Unmarshal(data, &ratchet); err != nil {
		return fmt.Errorf("parsing ratchet: %w", err)
	}
	if ratchet.SchemaVersion != 1 {
		return fmt.Errorf("ratchet schemaVersion must be 1, got %d", ratchet.SchemaVersion)
	}
	if len(ratchet.Targets) == 0 {
		return fmt.Errorf("ratchet has no targets")
	}

	knownTargets := map[string]bool{}
	for _, tgt := range targets {
		knownTargets[tgt] = true
	}
	var failures, missingSiblings []string
	for _, tgt := range targets {
		expectation, ok := ratchet.Targets[tgt]
		if !ok {
			continue
		}
		if invalid := invalidRatchetTarget(tgt, expectation); invalid != "" {
			failures = append(failures, invalid)
			continue
		}
		if expectation.MaxUndecided != nil {
			undecided := decisions[tgt].Undecided
			if undecided > *expectation.MaxUndecided {
				failures = append(failures, fmt.Sprintf("%s undecided=%d above ratchet maxUndecided=%d", tgt, undecided, *expectation.MaxUndecided))
			} else {
				fmt.Fprintf(stdout, "RATCHET ok %s: undecided=%d maxUndecided=%d\n", tgt, undecided, *expectation.MaxUndecided)
			}
		}
		if !assessable[tgt] {
			fmt.Fprintf(stdout, "RATCHET skip %s: target root absent\n", tgt)
			continue
		}
		proven := byTarget[tgt].Proven
		if proven < expectation.MinProven {
			failures = append(failures, fmt.Sprintf("%s proven=%d below ratchet minProven=%d", tgt, proven, expectation.MinProven))
		} else {
			fmt.Fprintf(stdout, "RATCHET ok %s: proven=%d minProven=%d\n", tgt, proven, expectation.MinProven)
		}
		if expectation.MaxUnticketed != nil {
			unticketed := decisions[tgt].Unticketed
			absent := strings.Join(missingRoots[tgt], ", ")
			switch {
			case unticketed <= *expectation.MaxUnticketed:
				fmt.Fprintf(stdout, "RATCHET ok %s: unticketed=%d maxUnticketed=%d\n", tgt, unticketed, *expectation.MaxUnticketed)
			case absent != "" && allowMissing:
				fmt.Fprintf(stdout, "RATCHET skip %s: unticketed=%d maxUnticketed=%d not assessable, sibling root(s) absent: %s (-allow-missing-repos)\n",
					tgt, unticketed, *expectation.MaxUnticketed, absent)
			case absent != "":
				missingSiblings = append(missingSiblings, fmt.Sprintf("%s: sibling root(s) not found: %s; their proofs were not counted, so unticketed=%d against maxUnticketed=%d cannot be judged",
					tgt, absent, unticketed, *expectation.MaxUnticketed))
			default:
				failures = append(failures, fmt.Sprintf("%s unticketed=%d above ratchet maxUnticketed=%d", tgt, unticketed, *expectation.MaxUnticketed))
			}
		}
	}
	for tgt := range ratchet.Targets {
		if !knownTargets[tgt] {
			failures = append(failures, fmt.Sprintf("%s is not a registry target", tgt))
		}
	}
	if ratchet.MaxUnmappedFields != nil {
		failures = append(failures, checkGraphQLLedger(defaultLedgerPaths, features, *ratchet.MaxUnmappedFields, stdout)...)
	}
	if ratchet.Release != nil {
		failures = append(failures, checkReleaseRatchet(*ratchet.Release, targets, progress, stdout)...)
	}
	var sections []string
	if len(failures) > 0 {
		sort.Strings(failures)
		sections = append(sections, "coverage ratchet failed:\n  "+strings.Join(failures, "\n  "))
	}
	if len(missingSiblings) > 0 {
		sections = append(sections, "missing sibling checkout (not a ratchet regression):\n  "+strings.Join(missingSiblings, "\n  "))
	}
	if len(sections) > 0 {
		return errors.New(strings.Join(sections, "\n"))
	}
	return nil
}

// invalidRatchetTarget reports a malformed ratchet entry, or "" when valid.
func invalidRatchetTarget(tgt string, expectation ratchetTarget) string {
	switch {
	case expectation.MinProven < 0:
		return tgt + " minProven is negative"
	case expectation.MaxUndecided != nil && *expectation.MaxUndecided < 0:
		return tgt + " maxUndecided is negative"
	case expectation.MaxUnticketed != nil && *expectation.MaxUnticketed < 0:
		return tgt + " maxUnticketed is negative"
	case tgt == serverTarget && (expectation.MaxUndecided != nil || expectation.MaxUnticketed != nil):
		return tgt + " is not a surface; maxUndecided and maxUnticketed do not apply"
	}
	return ""
}

// presentList renders the targets, marking absent (unassessable) ones.
func presentList(targets []string, assessable map[string]bool) string {
	var parts []string
	for _, t := range targets {
		if assessable[t] {
			parts = append(parts, t)
		} else {
			parts = append(parts, t+"(absent)")
		}
	}
	return strings.Join(parts, ", ")
}

// scanRoots scans every present root and returns, per target, the feature ids
// a surface-attributable test proves (covered) and those only a test shared
// across surfaces mentions (shared), plus the assessable targets. An absent
// required root makes its targets unassessable and says so on stdout.
func scanRoots(jobs []scanJob, stdout io.Writer) (covered, shared map[string]map[string]bool, assessable map[string]bool) {
	covered = map[string]map[string]bool{}
	shared = map[string]map[string]bool{}
	assessable = map[string]bool{}
	missingRequired := map[string]bool{}
	for _, job := range jobs {
		if _, statErr := os.Stat(job.dir); statErr != nil {
			if job.requiredUnless != "" {
				if _, oldErr := os.Stat(job.requiredUnless); oldErr != nil {
					fmt.Fprintf(stdout, "SKIP %s: root absent, %s unassessable\n", job.dir, strings.Join(job.targets, ", "))
					for _, tgt := range job.targets {
						missingRequired[tgt] = true
					}
				}
			}
			continue // root absent — it credits nothing
		}
		if !job.creditOnly {
			for _, tgt := range job.targets {
				assessable[tgt] = true
			}
		}
		proven, mentioned := scanMarkers(job)
		mergeCells(covered, proven)
		mergeCells(shared, mentioned)
	}
	for tgt := range missingRequired {
		delete(assessable, tgt)
	}
	return covered, shared, assessable
}

// missingSiblingRoots lists, per assessable target, the absent roots that would
// have credited it (CORE-4787). The web surface is assessable from Core's own
// app tests, yet some of its proofs live only in ../beamfall-web: without that
// checkout those cells look unproven and unticketed. Credit-only roots and roots
// whose requiredUnless fallback exists are optional and not listed. (A target
// with no present non-credit root is unassessable and so never listed.) A legacy root
// that a present root replaces (its requiredUnless lies inside the legacy
// root, as beamfall-apple-mobile-tv replaces beamfall-apple) is not listed for
// the targets the replacement covers.
func missingSiblingRoots(jobs []scanJob, assessable map[string]bool) map[string][]string {
	missing := map[string][]string{}
	seen := map[string]bool{}
	replaced := map[string]bool{} // legacy dir + "\x00" + target
	for _, job := range jobs {
		if job.requiredUnless == "" {
			continue
		}
		if _, err := os.Stat(job.dir); err != nil {
			continue
		}
		for _, legacy := range jobs {
			if legacy.dir != job.dir && strings.HasPrefix(job.requiredUnless, legacy.dir+"/") {
				for _, tgt := range job.targets {
					replaced[legacy.dir+"\x00"+tgt] = true
				}
			}
		}
	}
	for _, job := range jobs {
		if job.creditOnly {
			continue
		}
		if _, err := os.Stat(job.dir); err == nil {
			continue
		}
		if job.requiredUnless != "" {
			if _, err := os.Stat(job.requiredUnless); err == nil {
				continue
			}
		}
		for _, tgt := range job.targets {
			key := tgt + "\x00" + job.dir
			if !assessable[tgt] || seen[key] || replaced[job.dir+"\x00"+tgt] {
				continue
			}
			seen[key] = true
			missing[tgt] = append(missing[tgt], job.dir)
		}
	}
	return missing
}

// The ratchet requires only mandatory roots. A matrix import also needs every
// credit-only root, since its proofs could otherwise disappear from the cache.
func absentRoots(jobs []scanJob, includeCreditOnly bool) []string {
	seen := map[string]bool{}
	var absent []string
	for _, job := range jobs {
		if seen[job.dir] || (job.creditOnly && !includeCreditOnly) {
			continue
		}
		if job.requiredUnless != "" {
			if _, err := os.Stat(job.requiredUnless); err == nil {
				continue
			}
		}
		seen[job.dir] = true
		if _, err := os.Stat(job.dir); err != nil {
			absent = append(absent, job.dir)
		}
	}
	sort.Strings(absent)
	return absent
}

func mergeCells(into, from map[string]map[string]bool) {
	for tgt, ids := range from {
		if into[tgt] == nil {
			into[tgt] = map[string]bool{}
		}
		for id := range ids {
			into[tgt][id] = true
		}
	}
}

// scanMarkers walks job.dir and reads every test source whose name ends with
// job.ext. It returns proven[target][id] for markers that creditTargets
// attributes to a surface, and shared[target][id] for markers in tests shared
// across the root's surfaces, which prove no single surface.
func scanMarkers(job scanJob) (proven, shared map[string]map[string]bool) {
	proven = map[string]map[string]bool{}
	shared = map[string]map[string]bool{}
	// WalkDir does not descend into a symlinked root, so a symlinked client
	// checkout (a self-contained gate workspace) would silently count zero
	// proven cells. Walk the resolved root instead (CORE-1317).
	if resolved, err := filepath.EvalSymlinks(job.dir); err == nil {
		job.dir = resolved
	}
	_ = filepath.WalkDir(job.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			// A nested lane worktree (.wt-*) is a second checkout of the same
			// repo; counting its stale tests false-greens the ratchet.
			if path != job.dir && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".wt-")) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(job.dir, path)
		if relErr != nil || !strings.HasSuffix(path, job.ext) || !isTestSource(rel) {
			return nil
		}
		data, readErr := os.ReadFile(path) //nolint:gosec // test source walked under a repository directory
		if readErr != nil {
			return nil
		}
		for _, m := range markerRE.FindAllSubmatch(data, -1) {
			targets, attributable := job.creditTargets(rel, string(m[2]))
			cells := shared
			if attributable {
				cells = proven
			}
			for _, tgt := range targets {
				if cells[tgt] == nil {
					cells[tgt] = map[string]bool{}
				}
				cells[tgt][string(m[1])] = true
			}
		}
		return nil
	})
	return proven, shared
}

// creditTargets returns the surfaces a marker in the test at rel (relative to
// the root) proves, and whether that proof is attributable to them. A scoped
// marker (`feature:<id>@tvos,ipad`) names its surfaces; otherwise the first
// path component under a surface-only directory names them; otherwise a
// single-target root does. A marker in a test shared by a multi-surface root
// proves no surface on its own: it returns every root target, unattributed.
func (job scanJob) creditTargets(rel, scope string) (targets []string, attributable bool) {
	if scope != "" {
		return intersect(job.targets, strings.Split(scope, ",")), true
	}
	if len(job.targets) == 1 {
		return job.targets, true
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		for _, sd := range job.surfaces {
			if strings.HasPrefix(part, sd.prefix) {
				return intersect(job.targets, sd.targets), true
			}
		}
	}
	return job.targets, false
}

func intersect(all, want []string) []string {
	wanted := stringSet(want)
	var out []string
	for _, v := range all {
		if wanted[v] {
			out = append(out, v)
		}
	}
	return out
}

// skipDirs are build output and dependency trees: their tests belong to other
// projects or are copies of tests scanned at their source.
var skipDirs = map[string]bool{
	".build":       true,
	".git":         true,
	".gradle":      true,
	"DerivedData":  true,
	"node_modules": true,
}

// testDirs are directory names that hold only test sources: Swift `Tests`,
// Gradle `src/test` and `src/androidTest` source sets, and .NET `tests`.
var testDirs = map[string]bool{
	"test":        true,
	"tests":       true,
	"Tests":       true,
	"androidTest": true,
	"sharedTest":  true,
}

// isTestSource reports whether rel is a test source, so that a marker in app or
// library code cannot claim a proof: Go `_test.go`, web `*.test.*` and
// `*.spec.*`, `*Test` / `*Tests` files, and anything under a test directory
// or a `*Tests` test target.
func isTestSource(rel string) bool {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	name := parts[len(parts)-1]
	base := strings.TrimSuffix(name, filepath.Ext(name))
	if strings.HasSuffix(name, "_test.go") || strings.Contains(name, ".test.") || strings.Contains(name, ".spec.") ||
		strings.HasSuffix(base, "Test") || strings.HasSuffix(base, "Tests") {
		return true
	}
	for _, dir := range parts[:len(parts)-1] {
		if testDirs[dir] || strings.HasSuffix(dir, "Tests") {
			return true
		}
	}
	return false
}

// parseRegistry reads the regular subset of testing/features.yaml: the
// top-level schema version, `targets: [...]` and `fullParity: [...]` flow
// lists, plus each feature's required scalar/list fields and its optional
// `unsupported:`, `tickets:`, `release:` and `distributions:` blocks of
// `surface: value` lines.
// It is intentionally minimal (no YAML dependency — the project is
// stdlib-only) and fail-closed against the scanner target vocabulary that
// makes registry cells assessable.
func parseRegistry(path string) (targets []string, features []feature, err error) {
	targets, _, features, err = parseRegistryWithMeta(path)
	return targets, features, err
}

func parseRegistryWithMeta(path string) (targets, fullParity []string, features []feature, err error) {
	data, err := os.ReadFile(path) //nolint:gosec // registry path from the developer tool's command line
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reading registry: %w", err)
	}
	schemaVersion := 0
	var cur *feature
	block, blockIndent := "", 0
	featureIDs := map[string]bool{}
	flush := func() error {
		if cur == nil {
			return nil
		}
		var missing []string
		if cur.id == "" {
			missing = append(missing, "id")
		}
		if cur.area == "" {
			missing = append(missing, "area")
		}
		if cur.summary == "" {
			missing = append(missing, "summary")
		}
		if len(cur.adr) == 0 {
			missing = append(missing, "adr")
		}
		if len(cur.applies) == 0 {
			missing = append(missing, "applies")
		}
		if cur.status == "" {
			missing = append(missing, "status")
		}
		if len(missing) > 0 {
			return fmt.Errorf("feature %q missing required field(s): %s", cur.id, strings.Join(missing, ", "))
		}
		if !featureStatuses[cur.status] {
			return fmt.Errorf("feature %q has invalid status %q (want planned, partial, or shipped)", cur.id, cur.status)
		}
		if featureIDs[cur.id] {
			return fmt.Errorf("duplicate feature id %q", cur.id)
		}
		if duplicate, ok := firstDuplicate(cur.applies); ok {
			return fmt.Errorf("feature %q has duplicate applies target %q", cur.id, duplicate)
		}
		for _, name := range decisionBlocks {
			if m := *cur.block(name); m != nil && len(m) == 0 {
				return fmt.Errorf("feature %q has an empty %s block", cur.id, name)
			}
		}
		featureIDs[cur.id] = true
		features = append(features, *cur)
		cur = nil
		return nil
	}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(strings.TrimSuffix(raw, "\r"), " \t")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if block != "" {
			if indent > blockIndent {
				key, value, ok := strings.Cut(trimmed, ":")
				if !ok {
					return nil, nil, nil, fmt.Errorf("feature %q %s entry %q is not `surface: value`", cur.id, block, trimmed)
				}
				key, value = strings.TrimSpace(key), unquote(stripComment(value))
				entries := *cur.block(block)
				if _, dup := entries[key]; dup {
					return nil, nil, nil, fmt.Errorf("feature %q has duplicate %s surface %q", cur.id, block, key)
				}
				entries[key] = value
				continue
			}
			block = ""
		}
		if cur != nil {
			if name, inline, ok := blockStart(trimmed); ok {
				if inline {
					return nil, nil, nil, fmt.Errorf("feature %q %s must be a block of `surface: value` lines", cur.id, name)
				}
				entries := cur.block(name)
				if *entries != nil {
					return nil, nil, nil, fmt.Errorf("feature %q has more than one %s block", cur.id, name)
				}
				*entries = map[string]string{}
				block, blockIndent = name, indent
				continue
			}
		}
		if key := registryListKeyRE.FindStringSubmatch(trimmed); key != nil {
			fields := registryListRE.FindStringSubmatch(line)
			if fields == nil {
				return nil, nil, nil, fmt.Errorf("registry %s must be a one-line flow list [surface, ...], got %q", key[1], line)
			}
			list := &targets
			if key[1] == "fullParity" {
				list = &fullParity
			}
			if *list != nil {
				return nil, nil, nil, fmt.Errorf("registry has more than one %s list", key[1])
			}
			*list = append([]string{}, parseFlowList(fields[2])...)
			continue
		}
		if (indent == 0 && !registryHeaderRE.MatchString(line)) || trimmed[0] == '"' || trimmed[0] == '\'' {
			return nil, nil, nil, fmt.Errorf("unsupported registry declaration: %q", line)
		}
		if strings.HasPrefix(trimmed, "schemaVersion:") {
			value := strings.TrimSpace(trimmed[len("schemaVersion:"):])
			parsed, parseErr := strconv.Atoi(value)
			if parseErr != nil {
				return nil, nil, nil, fmt.Errorf("registry schemaVersion must be 1, got %q", value)
			}
			schemaVersion = parsed
			continue
		}
		if strings.HasPrefix(trimmed, "-") {
			if ferr := flush(); ferr != nil {
				return nil, nil, nil, ferr
			}
			match := registryIDRE.FindStringSubmatch(line)
			if match == nil {
				return nil, nil, nil, fmt.Errorf("missing required field(s): id or invalid id declaration %q", line)
			}
			cur = &feature{id: match[1]}
			continue
		}
		if cur != nil && strings.HasPrefix(trimmed, "area:") {
			cur.area = strings.TrimSpace(trimmed[len("area:"):])
			continue
		}
		if cur != nil && strings.HasPrefix(trimmed, "summary:") {
			cur.summary = strings.TrimSpace(trimmed[len("summary:"):])
			continue
		}
		if cur != nil && strings.HasPrefix(trimmed, "adr:") {
			cur.adr = parseFlowList(trimmed[len("adr:"):])
			continue
		}
		if cur != nil && strings.HasPrefix(trimmed, "applies:") {
			cur.applies = parseFlowList(trimmed[len("applies:"):])
			continue
		}
		if cur != nil && strings.HasPrefix(trimmed, "graphql:") {
			value := stripComment(trimmed[len("graphql:"):])
			if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
				return nil, nil, nil, fmt.Errorf("feature %q graphql must be a one-line flow list `[field, ...]`, got %q", cur.id, value)
			}
			cur.graphql = parseFlowList(value)
			if duplicate, ok := firstDuplicate(cur.graphql); ok {
				return nil, nil, nil, fmt.Errorf("feature %q has duplicate graphql field %q", cur.id, duplicate)
			}
			continue
		}
		if cur != nil && strings.HasPrefix(trimmed, "status:") {
			cur.status = strings.TrimSpace(trimmed[len("status:"):])
		}
	}
	if ferr := flush(); ferr != nil {
		return nil, nil, nil, ferr
	}
	if schemaVersion != 1 {
		return nil, nil, nil, fmt.Errorf("registry schemaVersion must be 1, got %d", schemaVersion)
	}
	if len(targets) == 0 {
		return nil, nil, nil, fmt.Errorf("registry has no top-level targets: list")
	}
	if duplicate, ok := firstDuplicate(targets); ok {
		return nil, nil, nil, fmt.Errorf("registry has duplicate top-level target %q", duplicate)
	}
	registryTargets := stringSet(targets)
	scannerTargets := map[string]bool{}
	for _, job := range scanJobs {
		for _, target := range job.targets {
			scannerTargets[target] = true
		}
	}
	if missing, unknown := setDifference(scannerTargets, registryTargets), setDifference(registryTargets, scannerTargets); len(missing) > 0 || len(unknown) > 0 {
		return nil, nil, nil, fmt.Errorf("registry targets do not match scanner targets (missing: %s; unknown: %s)", strings.Join(missing, ", "), strings.Join(unknown, ", "))
	}
	for _, feature := range features {
		for _, target := range feature.applies {
			if !registryTargets[target] {
				return nil, nil, nil, fmt.Errorf("feature %q applies to unknown target %q", feature.id, target)
			}
		}
	}
	if len(features) == 0 {
		return nil, nil, nil, fmt.Errorf("registry has no features")
	}
	if err := validateDecisions(registryTargets, fullParity, features); err != nil {
		return nil, nil, nil, err
	}
	if fullParity == nil {
		fullParity = []string{}
	}
	return targets, fullParity, features, nil
}

// blockStart reports whether a trimmed line opens a decision block, and
// whether it wrongly carries an inline value.
func blockStart(trimmed string) (name string, inline, ok bool) {
	for _, name := range decisionBlocks {
		if rest, found := strings.CutPrefix(trimmed, name+":"); found {
			return name, stripComment(rest) != "", true
		}
	}
	return "", false, false
}

// validateDecisions enforces the ADR-0237 surface-decision rules: blocks name
// surfaces only; an unsupported surface has a reason and is not in applies; a
// ticket, release or distribution names a surface in applies; values are well
// formed; and an exclusion on a full-parity surface records the owner's dated
// decision. A distributions block is complete when present so a platform claim
// cannot silently stand in for an App Store, Google Play or direct claim.
func validateDecisions(registryTargets map[string]bool, fullParity []string, features []feature) error {
	if duplicate, ok := firstDuplicate(fullParity); ok {
		return fmt.Errorf("registry has duplicate fullParity surface %q", duplicate)
	}
	parity := stringSet(fullParity)
	for _, surface := range fullParity {
		if !registryTargets[surface] || surface == serverTarget {
			return fmt.Errorf("fullParity names %q, which is not a surface", surface)
		}
	}
	for _, f := range features {
		applies := stringSet(f.applies)
		for _, name := range decisionBlocks {
			for _, surface := range sortedKeys(*f.block(name)) {
				value := (*f.block(name))[surface]
				if !registryTargets[surface] || surface == serverTarget {
					return fmt.Errorf("feature %q %s names %q, which is not a surface", f.id, name, surface)
				}
				switch name {
				case "unsupported":
					if applies[surface] {
						return fmt.Errorf("feature %q is both in applies and unsupported for %q", f.id, surface)
					}
					if value == "" {
						return fmt.Errorf("feature %q unsupported %q has no reason", f.id, surface)
					}
					if parity[surface] && !ownerDecisionRE.MatchString(value) {
						return fmt.Errorf("feature %q unsupported %q needs an owner decision: %q is a full-parity surface, so the reason must carry (owner YYYY-MM-DD)", f.id, surface, surface)
					}
				case "tickets":
					if !applies[surface] {
						return fmt.Errorf("feature %q has a ticket for %q, which is not in applies", f.id, surface)
					}
					if !ticketRE.MatchString(value) {
						return fmt.Errorf("feature %q ticket %q for %q is not a ticket ID (want PREFIX-NUMBER)", f.id, value, surface)
					}
				case "release":
					if !applies[surface] {
						return fmt.Errorf("feature %q has a release for %q, which is not in applies", f.id, surface)
					}
					if !releaseRE.MatchString(value) {
						return fmt.Errorf("feature %q release %q for %q is not a version (want X.Y or X.Y.Z)", f.id, value, surface)
					}
				case "distributions":
					if !applies[surface] {
						return fmt.Errorf("feature %q has distributions for %q, which is not in applies", f.id, surface)
					}
					if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
						return fmt.Errorf("feature %q distributions for %q must be a one-line flow list `[channel, ...]`, got %q", f.id, surface, value)
					}
					channels := parseFlowList(value)
					if len(channels) == 0 {
						return fmt.Errorf("feature %q distributions for %q has no channels", f.id, surface)
					}
					if duplicate, ok := firstDuplicate(channels); ok {
						return fmt.Errorf("feature %q distributions for %q has duplicate channel %q", f.id, surface, duplicate)
					}
					for _, channel := range channels {
						if !distributionChannels[channel] {
							return fmt.Errorf("feature %q distributions for %q names unknown channel %q", f.id, surface, channel)
						}
					}
				}
			}
		}
		if f.distributions != nil {
			for _, surface := range f.applies {
				if surface != serverTarget && f.distributions[surface] == "" {
					return fmt.Errorf("feature %q distributions omits applicable surface %q", f.id, surface)
				}
			}
		}
	}
	return nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// stripComment trims value and drops a trailing YAML comment: a `#` at the
// start or after whitespace, outside a leading quoted scalar.
func stripComment(value string) string {
	value = strings.TrimSpace(value)
	var quote byte
	if len(value) > 0 && (value[0] == '"' || value[0] == '\'') {
		quote = value[0]
	}
	for i := 0; i < len(value); i++ {
		if quote != 0 {
			if i == 0 {
				continue
			}
			switch {
			case quote == '"' && value[i] == '\\':
				i++
			case quote == '\'' && value[i] == '\'' && i+1 < len(value) && value[i+1] == '\'':
				i++
			case value[i] == quote:
				quote = 0
			}
			continue
		}
		if value[i] == '#' && (i == 0 || value[i-1] == ' ' || value[i-1] == '\t') {
			return strings.TrimSpace(value[:i])
		}
	}
	return value
}

// unquote decodes the JSON-style strings emitted by intake and YAML doubled apostrophes.
func unquote(value string) string {
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		return strings.ReplaceAll(value[1:len(value)-1], "''", "'")
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		if decoded, err := strconv.Unquote(value); err == nil {
			return decoded
		}
		return value[1 : len(value)-1]
	}
	return value
}

func firstDuplicate(values []string) (string, bool) {
	seen := map[string]bool{}
	for _, value := range values {
		if seen[value] {
			return value, true
		}
		seen[value] = true
	}
	return "", false
}

func stringSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

func setDifference(left, right map[string]bool) []string {
	var difference []string
	for value := range left {
		if !right[value] {
			difference = append(difference, value)
		}
	}
	sort.Strings(difference)
	return difference
}

// parseFlowList parses a single-line YAML flow list: `[a, b, c]` -> ["a","b","c"].
func parseFlowList(s string) []string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	var out []string
	for _, part := range strings.Split(s, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}
