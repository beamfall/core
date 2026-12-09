package conformance

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/playerspec"
)

// The Player Spec vectors (ADR-0246 §4.4) are the shared truth every client
// and the plugin SDK run. Each vector's inputs are hand-written; its expect
// block is what core produces. -update-player-spec rewrites the expect
// blocks from core; every change they show must be reviewed by hand before
// commit, because a rewritten vector is a changed contract.
var updatePlayerSpecVectors = flag.Bool("update-player-spec", false, "rewrite the expect blocks in contracts/player-spec/v1/vectors-*.json from core")

type playerSpecResolutionVectors struct {
	SchemaVersion    int                          `json:"schemaVersion"`
	PresetsVersion   string                       `json:"presetsVersion"`
	Description      string                       `json:"description"`
	Validation       []playerSpecValidationVector `json:"validation"`
	Resolution       []playerSpecResolveVector    `json:"resolution"`
	Canonicalization []playerSpecCanonicalVector  `json:"canonicalization"`
	Digest           []playerSpecDigestVector     `json:"digest"`
}

type playerSpecValidationVector struct {
	Name    string               `json:"name"`
	ADR     string               `json:"adr"`
	Context playerspec.Context   `json:"context"`
	Specs   []json.RawMessage    `json:"specs"`
	Expect  playerSpecValidation `json:"expect"`
}

type playerSpecValidation struct {
	Accepted    []string                `json:"accepted"`
	Diagnostics []playerspec.Diagnostic `json:"diagnostics"`
}

type playerSpecResolveVector struct {
	Name      string            `json:"name"`
	ADR       string            `json:"adr"`
	FaultStep int               `json:"faultStep,omitempty"`
	Input     playerspec.Input  `json:"input"`
	Expect    playerspec.Result `json:"expect"`
}

type playerSpecCanonicalVector struct {
	Name      string          `json:"name"`
	Value     json.RawMessage `json:"value"`
	Canonical string          `json:"canonical"`
}

type playerSpecDigestVector struct {
	Name      string                        `json:"name"`
	Spec      playerspec.ResolvedPlayerSpec `json:"spec"`
	Canonical string                        `json:"canonical"`
	Digest    string                        `json:"digest"`
}

type playerSpecRenderVectors struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Description   string                   `json:"description"`
	Vectors       []playerSpecRenderVector `json:"vectors"`
}

type playerSpecRenderVector struct {
	Name   string                        `json:"name"`
	ADR    string                        `json:"adr"`
	Input  playerspec.Input              `json:"input"`
	Client playerspec.ClientFacts        `json:"clientFacts"`
	Spec   playerspec.ResolvedPlayerSpec `json:"spec"`
	Expect playerspec.RenderModel        `json:"expect"`
}

func playerSpecContractPath(t *testing.T, name string) string {
	return filepath.Join(repoRoot(t), "contracts", "player-spec", "v1", name)
}

func readPlayerSpecVectors(t *testing.T, name string, into any) []byte {
	t.Helper()
	raw, err := os.ReadFile(playerSpecContractPath(t, name))
	if err != nil {
		t.Fatal(err)
	}
	strictDecode(t, name, raw, into)
	return raw
}

func writePlayerSpecVectors(t *testing.T, name string, doc any) {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(playerSpecContractPath(t, name), buf.Bytes(), 0o644); err != nil { // #nosec G306 -- a committed contract file must stay world-readable
		t.Fatal(err)
	}
}

// sameJSON compares through JSON so nil and empty slices match the wire.
func sameJSON(t *testing.T, got, want any) bool {
	t.Helper()
	a, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(a, b)
}

func TestPlayerSpecResolutionVectors(t *testing.T) {
	var doc playerSpecResolutionVectors
	raw := readPlayerSpecVectors(t, "vectors-resolution.json", &doc)
	if doc.SchemaVersion != playerspec.SchemaVersion || doc.PresetsVersion != playerspec.PresetsVersion {
		t.Fatalf("vectors pin schema %d presets %s; core is %d / %s", doc.SchemaVersion, doc.PresetsVersion, playerspec.SchemaVersion, playerspec.PresetsVersion)
	}
	names := map[string]bool{}
	unique := func(name string) {
		if name == "" || names[name] {
			t.Fatalf("vector name %q empty or duplicated", name)
		}
		names[name] = true
	}
	for i := range doc.Validation {
		v := &doc.Validation[i]
		unique(v.Name)
		accepted, diags := playerspec.ValidateBundle(v.Specs, v.Context)
		got := playerSpecValidation{Accepted: []string{}, Diagnostics: diags}
		for _, spec := range accepted {
			got.Accepted = append(got.Accepted, spec.ID)
		}
		if got.Diagnostics == nil {
			got.Diagnostics = []playerspec.Diagnostic{}
		}
		if *updatePlayerSpecVectors {
			v.Expect = got
		} else if !sameJSON(t, got, v.Expect) {
			t.Errorf("validation %s: got %+v, want %+v", v.Name, got, v.Expect)
		}
	}
	for i := range doc.Resolution {
		v := &doc.Resolution[i]
		unique(v.Name)
		var got playerspec.Result
		if v.FaultStep != 0 {
			got = playerspec.ResolveInjectingFault(v.Input, v.FaultStep)
		} else {
			got = playerspec.Resolve(v.Input)
		}
		if got.Spec.Ref.Digest != playerspec.Digest(got.Spec) {
			t.Errorf("resolution %s: ref.digest does not match the spec", v.Name)
		}
		if *updatePlayerSpecVectors {
			v.Expect = got
		} else if !sameJSON(t, got, v.Expect) {
			gotJSON, _ := json.Marshal(got)
			t.Errorf("resolution %s:\n got  %s", v.Name, gotJSON)
		}
	}
	for i := range doc.Canonicalization {
		v := &doc.Canonicalization[i]
		unique(v.Name)
		var value any
		dec := json.NewDecoder(bytes.NewReader(v.Value))
		dec.UseNumber()
		if err := dec.Decode(&value); err != nil {
			t.Fatalf("canonicalization %s: %v", v.Name, err)
		}
		got, err := playerspec.Canonicalize(value)
		if err != nil {
			t.Fatalf("canonicalization %s: %v", v.Name, err)
		}
		if *updatePlayerSpecVectors {
			v.Canonical = got
		} else if got != v.Canonical {
			t.Errorf("canonicalization %s: got %s, want %s", v.Name, got, v.Canonical)
		}
	}
	for i := range doc.Digest {
		v := &doc.Digest[i]
		unique(v.Name)
		canonical, err := playerspec.CanonicalDigestInput(v.Spec)
		if err != nil {
			t.Fatal(err)
		}
		digest := playerspec.Digest(v.Spec)
		if *updatePlayerSpecVectors {
			v.Canonical, v.Digest = canonical, digest
		} else if canonical != v.Canonical || digest != v.Digest {
			t.Errorf("digest %s: got %s / %s", v.Name, digest, canonical)
		}
	}
	if *updatePlayerSpecVectors {
		writePlayerSpecVectors(t, "vectors-resolution.json", doc)
		return
	}
	requireNegativeVectors(t, raw)
}

// requireNegativeVectors keeps every ADR-0246 §4.4 negative case present, so
// a vector cannot be dropped silently.
func requireNegativeVectors(t *testing.T, raw []byte) {
	t.Helper()
	for _, name := range []string{
		"reject-unknown-field", "reject-unknown-value", "reject-out-of-bounds",
		"reject-speed-steps-without-one", "reject-contradictory-control-and-option",
		"ignore-newer-schema-version", "reject-empty-transport", "reject-no-navigation",
		"reject-hostile-more", "accept-skip-300", "reject-skip-301", "clamp-user-skip-override",
		"managed-profile-autoplay-off", "guarantee-audio-subtitles-with-subtitles", "revoked-plugin-falls-back",
	} {
		if !bytes.Contains(raw, []byte(`"name": "`+name+`"`)) {
			t.Errorf("required vector %s is missing", name)
		}
	}
}

func TestPlayerSpecRenderVectors(t *testing.T) {
	var doc playerSpecRenderVectors
	readPlayerSpecVectors(t, "vectors-render.json", &doc)
	if doc.SchemaVersion != playerspec.SchemaVersion {
		t.Fatalf("render vectors schema %d, core %d", doc.SchemaVersion, playerspec.SchemaVersion)
	}
	for i := range doc.Vectors {
		v := &doc.Vectors[i]
		spec := playerspec.Resolve(v.Input).Spec
		got := playerspec.Render(spec, v.Client)
		if *updatePlayerSpecVectors {
			v.Spec, v.Expect = spec, got
			continue
		}
		if !sameJSON(t, spec, v.Spec) {
			t.Errorf("render %s: resolved spec drifted from the vector", v.Name)
		}
		if again := playerspec.Render(v.Spec, v.Client); !sameJSON(t, again, v.Expect) {
			gotJSON, _ := json.Marshal(again)
			t.Errorf("render %s:\n got %s", v.Name, gotJSON)
		}
		assertRenderInvariants(t, v.Name, got)
	}
	if *updatePlayerSpecVectors {
		writePlayerSpecVectors(t, "vectors-render.json", doc)
	}
}

func assertRenderInvariants(t *testing.T, name string, m playerspec.RenderModel) {
	t.Helper()
	primary := make([]string, 0, len(m.Primary))
	for _, c := range m.Primary {
		primary = append(primary, c.Control)
	}
	if !slices.Contains(primary, playerspec.ControlPlayPause) || m.InitialFocus != playerspec.ControlPlayPause {
		t.Errorf("render %s: play-pause missing from primary or not initial focus", name)
	}
	if len(m.Tabs) == 0 || m.Commands.Exit.Action != "exit" || m.Invariants.ExitRebindable || m.Invariants.VisualizerAutoStart || !m.Invariants.PositionShown {
		t.Errorf("render %s: a §6.2 invariant failed: %+v", name, m)
	}
}

// TestPlayerSpecRenderGoldenTVLongForm is a hand-written golden, independent
// of -update: a TV remote on long-form audio with chapters.
func TestPlayerSpecRenderGoldenTVLongForm(t *testing.T) {
	spec := playerspec.Resolve(playerspec.Input{
		Library: playerspec.LibraryLayer{Pin: &playerspec.LibraryPin{Preset: playerspec.PresetAudioLongForm}},
		Facts:   playerspec.Facts{HasChapters: true},
	}).Spec
	m := playerspec.Render(spec, playerspec.ClientFacts{HasChapters: true, Seekable: true, HasNextItem: true})
	var controls []string
	for _, row := range [][]playerspec.RenderedControl{m.Primary, m.Secondary} {
		for _, c := range row {
			if c.Control != playerspec.ControlPlayPause {
				controls = append(controls, c.Control)
			}
		}
	}
	want := []string{"skip-back", "skip-forward", "speed", "sleep-timer", "chapters", "up-next", "more"}
	if !reflect.DeepEqual(controls, want) {
		t.Fatalf("tvOS long-form controls = %v, want %v", controls, want)
	}
	if m.ChromeHidden.Left != (playerspec.InputAction{Action: "skip-back", Seconds: 15}) ||
		m.ChromeHidden.Right != (playerspec.InputAction{Action: "skip-forward", Seconds: 30}) ||
		m.ChromeHidden.Down.Action != "open-queue" ||
		m.Scrubber.Left.Action != "scrub-backward" || m.Scrubber.Right.Action != "scrub-forward" ||
		m.Commands.NextTrack.Action != "next-chapter" {
		t.Fatalf("tvOS long-form input map = %+v / %+v / %+v", m.ChromeHidden, m.Scrubber, m.Commands)
	}
}

// TestPlayerSpecRenderGoldenPodcastScrubberSkips is a hand-written golden,
// independent of -update: under skip-interval-scrubber the focused scrubber
// skips 15/30 like the hidden chrome, the stream stays seekable, and video
// keeps scrubbing (owner decision 2026-12-09).
func TestPlayerSpecRenderGoldenPodcastScrubberSkips(t *testing.T) {
	spec := playerspec.Resolve(playerspec.Input{
		Library: playerspec.LibraryLayer{Pin: &playerspec.LibraryPin{Preset: playerspec.PresetAudioLongForm}},
	}).Spec
	spec.Inputs.Horizontal = "skip-interval-scrubber"
	m := playerspec.Render(spec, playerspec.ClientFacts{Seekable: true})
	back := playerspec.InputAction{Action: "skip-back", Seconds: 15}
	forward := playerspec.InputAction{Action: "skip-forward", Seconds: 30}
	if m.Scrubber.Left != back || m.Scrubber.Right != forward ||
		m.ChromeHidden.Left != back || m.ChromeHidden.Right != forward ||
		m.ChromeHidden.Down.Action != "open-queue" ||
		m.Commands.Rewind != back || m.Commands.FastForward != forward || !m.Invariants.ScrubberSeekable {
		t.Fatalf("podcast input map = %+v / %+v / %+v", m.ChromeHidden, m.Scrubber, m.Commands)
	}
	if notSeekable := playerspec.Render(spec, playerspec.ClientFacts{}); notSeekable.Scrubber.Left.Action != "none" {
		t.Fatalf("unseekable podcast scrubber = %+v", notSeekable.Scrubber)
	}
	video := playerspec.Render(playerspec.Resolve(playerspec.Input{Facts: playerspec.Facts{HasVideo: true}}).Spec,
		playerspec.ClientFacts{HasVideo: true, Seekable: true})
	if video.Scrubber.Left.Action != "scrub-backward" || video.ChromeHidden.Down.Action != "open-sheet" {
		t.Fatalf("video input map changed = %+v / %+v", video.ChromeHidden, video.Scrubber)
	}
}
