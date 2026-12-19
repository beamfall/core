package main

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestIsTestSource(t *testing.T) {
	for rel, want := range map[string]bool{
		"store/store_test.go":                             true,
		"src/areas/home/Home.test.tsx":                    true,
		"e2e/home.spec.ts":                                true,
		"Tests/BeamfallKitTests/HomeTests.swift":          true,
		"Tests/BeamfallCatalog/Catalog.swift":             true,
		"app-mobile/src/test/java/beamfall/HomeTest.kt":   true,
		"app-tv/src/androidTest/java/beamfall/Player.kt":  true,
		"tests/Beamfall.Windows.Tests/HomeViewModel.cs":   true,
		"Sources/BeamfallManager/Playback.swift":          false,
		"Sources/BeamfallUITest/Harness.swift":            false,
		"app-mobile/src/main/java/beamfall/HomeScreen.kt": false,
		"src/Beamfall.Windows/Contest.cs":                 false,
		"src/Beamfall.Windows/Views/HomeView.cs":          false,
	} {
		if got := isTestSource(rel); got != want {
			t.Errorf("isTestSource(%q) = %v, want %v", rel, got, want)
		}
	}
}

// TestScanCreditsSurfacesNotRepos: a proof credits a surface only when it is
// attributable to it (scoped marker, surface-only directory or single-surface
// root); a shared test is reported as shared-only, and app code, build trees
// and dependency trees prove nothing.
func TestScanCreditsSurfacesNotRepos(t *testing.T) {
	root := t.TempDir()
	apple := filepath.Join(root, "beamfall-apple")
	kit := filepath.Join(root, "beamfall-apple-ui")
	files := map[string]string{
		filepath.Join(apple, "Tests", "BeamfallKitTests", "SharedTests.swift"):    "// feature:shared-proof\n// feature:scoped-proof@tvos,ipad,windows",
		filepath.Join(apple, "Tests", "BeamfallTVE2E", "HomeUITests.swift"):       "// feature:tv-proof",
		filepath.Join(apple, "Tests", "BeamfallMobileE2E", "HomeUITests.swift"):   "// feature:mobile-proof",
		filepath.Join(apple, "Sources", "BeamfallManager", "Playback.swift"):      "// feature:app-code",
		filepath.Join(apple, ".build", "checkouts", "x", "Tests", "XTests.swift"): "// feature:dependency",
		filepath.Join(kit, "Tests", "BeamfallKitTests", "KitTests.swift"):         "// feature:kit-proof@macos\n// feature:kit-shared",
	}
	for path, body := range files {
		writeSwift(t, path, body)
	}
	jobs := []scanJob{
		{dir: apple, ext: ".swift", targets: []string{"tvos", "iphone", "ipad", "macos"}, surfaces: appleSurfaceDirs},
		{dir: kit, ext: ".swift", targets: []string{"tvos", "iphone", "ipad", "macos"}, surfaces: appleSurfaceDirs, creditOnly: true},
	}
	var out strings.Builder
	covered, shared, assessable := scanRoots(jobs, &out)
	cells := func(m map[string]map[string]bool) map[string][]string {
		got := map[string][]string{}
		for tgt, ids := range m {
			for id := range ids {
				got[id] = append(got[id], tgt)
			}
		}
		for id := range got {
			sort.Strings(got[id])
		}
		return got
	}
	wantCovered := map[string][]string{
		"scoped-proof": {"ipad", "tvos"},
		"tv-proof":     {"tvos"},
		"mobile-proof": {"ipad", "iphone"},
		"kit-proof":    {"macos"},
	}
	if got := cells(covered); !reflect.DeepEqual(got, wantCovered) {
		t.Errorf("covered = %v, want %v", got, wantCovered)
	}
	all := []string{"ipad", "iphone", "macos", "tvos"}
	wantShared := map[string][]string{"shared-proof": all, "kit-shared": all}
	if got := cells(shared); !reflect.DeepEqual(got, wantShared) {
		t.Errorf("shared = %v, want %v", got, wantShared)
	}
	if want := map[string]bool{"tvos": true, "iphone": true, "ipad": true, "macos": true}; !reflect.DeepEqual(assessable, want) {
		t.Errorf("assessable = %v, want %v", assessable, want)
	}
}

// A UI kit root alone does not make its surfaces assessable: without the app
// repo they stay unassessable even though the kit's tests prove features.
func TestCreditOnlyRootAloneIsNotAssessable(t *testing.T) {
	root := t.TempDir()
	kit := filepath.Join(root, "beamfall-android-ui")
	writeSwift(t, filepath.Join(kit, "kit", "src", "test", "HomeTest.kt"), "// feature:kit-proof@androidtv")
	jobs := []scanJob{
		{dir: filepath.Join(root, "beamfall-android"), ext: ".kt", targets: []string{"androidtv", "androidmobile"}, surfaces: androidSurfaceDirs},
		{dir: kit, ext: ".kt", targets: []string{"androidtv", "androidmobile"}, surfaces: androidSurfaceDirs, creditOnly: true},
	}
	var out strings.Builder
	covered, _, assessable := scanRoots(jobs, &out)
	if len(assessable) != 0 {
		t.Errorf("assessable = %v, want none", assessable)
	}
	if !covered["androidtv"]["kit-proof"] || covered["androidmobile"]["kit-proof"] {
		t.Errorf("covered = %v, want kit-proof on androidtv only", covered)
	}
}

// TestRunListsSharedOnlyCells: a shared Apple test leaves its surfaces missing
// and lists them as SHARED-ONLY; a scoped marker proves its surface.
func TestRunListsSharedOnlyCells(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSwift(t, registryPath, strings.TrimSpace(decisionRegistry))
	writeSwift(t, filepath.Join("apple", "Tests", "BeamfallKitTests", "PartyTests.swift"),
		"// feature:watch-party\n// feature:search-keyword@ipad")
	withScanJobs(t, []scanJob{
		{dir: "internal", ext: "_test.go", targets: []string{"server"}},
		{dir: "web", ext: ".test.ts", targets: []string{"web"}},
		{dir: "apple", ext: ".swift", targets: []string{"tvos", "iphone", "ipad"}, surfaces: appleSurfaceDirs},
		{dir: "android", ext: ".kt", targets: []string{"androidtv"}},
	})
	var stdout, stderr strings.Builder
	if code := run(runOptions{}, &stdout, &stderr); code != 0 {
		t.Fatalf("run = %d, stderr %s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"ok  search-keyword @ ipad", "SHARED-ONLY (1 missing cell(s)", "~~  watch-party @ tvos", "--  watch-party @ tvos"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "~~  search-keyword") {
		t.Errorf("scoped proof listed as shared-only:\n%s", out)
	}

	// Strict areas fail on cells with no proof, not on shared-only ones.
	writeSwift(t, filepath.Join("internal", "party_test.go"), "// feature:watch-party feature:search-keyword")
	writeSwift(t, filepath.Join("web", "party.test.ts"), "// feature:watch-party feature:search-keyword")
	for _, tc := range []struct {
		area string
		want int
	}{{"playback", 0}, {"browse", 1}} {
		stdout.Reset()
		stderr.Reset()
		if code := run(runOptions{strictAreas: tc.area}, &stdout, &stderr); code != tc.want {
			t.Errorf("strict area %s: run = %d, want %d; stderr %s", tc.area, code, tc.want, stderr.String())
		}
	}
	if !strings.Contains(stderr.String(), "search-keyword @ tvos") {
		t.Errorf("strict browse stderr lacks the unproven cell: %s", stderr.String())
	}
}

func TestScanMarkersFollowsSymlinkedRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "PlayerTests.swift"), []byte("// feature:play-video\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "beamfall-apple")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	proven, _ := scanMarkers(scanJob{dir: link, ext: ".swift", targets: []string{"ios"}})
	if !proven["ios"]["play-video"] {
		t.Fatalf("symlinked root: proven = %v, want ios/play-video", proven)
	}
}

// TestSiblingWebRootCreditsWebMarkers checks the real scanJobs: a feature marker in a
// beamfall-web test credits web, a non-test source and node_modules credit nothing, and
// an absent sibling credits nothing (CORE-4316).
func TestSiblingWebRootCreditsWebMarkers(t *testing.T) {
	root := t.TempDir()
	core := filepath.Join(root, "beamfall")
	web := filepath.Join(root, "beamfall-web")
	files := map[string]string{
		filepath.Join(web, "test", "a.test.ts"):              "// feature:web-proof@web",
		filepath.Join(web, "src", "b.test.tsx"):              "// feature:web-tsx",
		filepath.Join(web, "src", "c.ts"):                    "// feature:not-a-test",
		filepath.Join(web, "node_modules", "x", "d.test.ts"): "// feature:dependency",
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(core, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(core)
	covered, _, assessable := scanRoots(scanJobs, io.Discard)
	if !assessable["web"] {
		t.Fatalf("web unassessable with beamfall-web present")
	}
	for _, id := range []string{"web-proof", "web-tsx"} {
		if !covered["web"][id] {
			t.Errorf("web marker %q not credited: %v", id, covered["web"])
		}
	}
	for _, id := range []string{"not-a-test", "dependency"} {
		if covered["web"][id] {
			t.Errorf("%q credited to web", id)
		}
	}
	if err := os.RemoveAll(web); err != nil {
		t.Fatal(err)
	}
	covered, _, _ = scanRoots(scanJobs, io.Discard)
	if len(covered["web"]) != 0 {
		t.Errorf("absent beamfall-web credited web: %v", covered["web"])
	}
}

// TestIPhoneDuoAttribution verifies CORE-2615: plain feature:<id> markers in
// shared Apple tests or BeamfallMobile tests do not credit iphoneduo, while
// feature:<id>@iphoneduo, Duo-simulator test paths (BeamfallDuo* /
// BeamfallMobileDuo*), and tests targeting the iPhone Duo simulator device
// type do.
func TestIPhoneDuoAttribution(t *testing.T) {
	root := t.TempDir()
	apple := filepath.Join(root, "beamfall-apple")
	kit := filepath.Join(root, "beamfall-apple-ui")
	files := map[string]string{
		filepath.Join(apple, "Tests", "BeamfallKitTests", "SharedTests.swift"):            "// feature:plain-shared\n// feature:scoped-duo@iphoneduo",
		filepath.Join(apple, "Tests", "BeamfallMobileE2E", "HomeUITests.swift"):           "// feature:mobile-only",
		filepath.Join(apple, "Tests", "BeamfallTVE2E", "TVUITests.swift"):                 "// feature:tv-only",
		filepath.Join(apple, "Tests", "BeamfallDuoE2E", "FoldSmokeTests.swift"):           "// feature:duo-dir-proof",
		filepath.Join(apple, "Tests", "BeamfallMobileDuoE2E", "UnfoldTests.swift"):        "// feature:mobile-duo-dir-proof",
		filepath.Join(apple, "Tests", "BeamfallMobileE2E", "DuoSimDeviceTypeTests.swift"): "// " + duoSimulatorDeviceType + "\n// feature:duo-sim-device-proof",
		filepath.Join(kit, "Tests", "BeamfallKitTests", "KitDuoTests.swift"):              "// feature:kit-duo@iphoneduo\n// feature:kit-plain",
	}
	for path, body := range files {
		writeSwift(t, path, body)
	}
	jobs := []scanJob{
		{dir: apple, ext: ".swift", targets: []string{"tvos", "iphone", duoSurface, "ipad", "macos"}, surfaces: appleSurfaceDirs},
		{dir: kit, ext: ".swift", targets: []string{"tvos", "iphone", duoSurface, "ipad", "macos"}, surfaces: appleSurfaceDirs, creditOnly: true},
	}
	var out strings.Builder
	covered, shared, assessable := scanRoots(jobs, &out)
	if !assessable[duoSurface] {
		t.Fatalf("iphoneduo not assessable: %v", assessable)
	}

	// Plain markers in shared Apple tests, BeamfallMobile, BeamfallTV, and UI kit must NOT prove iphoneduo.
	for _, id := range []string{"plain-shared", "mobile-only", "tv-only", "kit-plain"} {
		if covered[duoSurface][id] {
			t.Errorf("plain marker %q wrongly proved iphoneduo", id)
		}
	}
	// BeamfallMobile still proves iphone and ipad, not iphoneduo.
	if !covered["iphone"]["mobile-only"] || !covered["ipad"]["mobile-only"] {
		t.Errorf("mobile-only should prove iphone and ipad: covered=%v", covered)
	}
	// Shared Apple tests still record iphoneduo as shared-only (not proven).
	if !shared[duoSurface]["plain-shared"] || !shared[duoSurface]["kit-plain"] {
		t.Errorf("shared Apple tests should record iphoneduo in shared: %v", shared[duoSurface])
	}

	// Scoped @iphoneduo markers, Duo test directories, and Duo simulator device-type tests MUST prove iphoneduo only.
	for _, id := range []string{"scoped-duo", "duo-dir-proof", "mobile-duo-dir-proof", "duo-sim-device-proof", "kit-duo"} {
		if !covered[duoSurface][id] {
			t.Errorf("%q did not prove iphoneduo: covered[iphoneduo]=%v", id, covered[duoSurface])
		}
		for _, other := range []string{"iphone", "ipad", "tvos", "macos"} {
			if covered[other][id] {
				t.Errorf("Duo proof %q wrongly credited %s", id, other)
			}
		}
	}
}

// TestRunReportsIPhoneDuoSurface verifies that featurecheck prints iphoneduo
// in both PER-TARGET and PER-SURFACE DECISIONS when listed in testing/features.yaml.
func TestRunReportsIPhoneDuoSurface(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSwift(t, registryPath, strings.TrimSpace(`
schemaVersion: 1
targets: [server, iphone, iphoneduo]
features:
  - id: fold-shell
    area: client
    summary: Adaptive shell
    adr: ["0092"]
    applies: [iphone, iphoneduo]
    status: partial
    tickets:
      iphoneduo: CORE-1032
  - id: desktop-only
    area: client
    summary: Server only
    adr: ["0092"]
    applies: [server]
    status: shipped
    unsupported:
      iphone: Server only.
      iphoneduo: Server only.
`))
	writeSwift(t, filepath.Join("apple", "Tests", "BeamfallMobileE2E", "ShellTests.swift"), "// feature:fold-shell")
	withScanJobs(t, []scanJob{
		{dir: "internal", ext: "_test.go", targets: []string{"server"}},
		{dir: "apple", ext: ".swift", targets: []string{"iphone", duoSurface}, surfaces: appleSurfaceDirs},
	})
	var stdout, stderr strings.Builder
	if code := run(runOptions{}, &stdout, &stderr); code != 0 {
		t.Fatalf("run = %d, stderr %s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"  iphone: applicable=1 proven=1 missing=0 unassessable=0",
		"  iphoneduo: applicable=1 proven=0 missing=1 unassessable=0",
		"  iphone: supported=1 planned=0 unsupported=1 undecided=0 unticketed=0",
		"  iphoneduo: supported=0 planned=1 unsupported=1 undecided=0 unticketed=0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}
