package conformance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type viewerLayoutStyle struct {
	Key     string   `json:"key"`
	Values  []string `json:"values"`
	Default string   `json:"default"`
}

type viewerLayoutResolveCase struct {
	Name   string  `json:"name"`
	Key    string  `json:"key"`
	Stored *string `json:"stored"`
	Want   string  `json:"want"`
}

type viewerLayoutStylesFixture struct {
	ADR          string                    `json:"adr"`
	Transport    string                    `json:"transport"`
	DefaultRule  string                    `json:"defaultRule"`
	Styles       []viewerLayoutStyle       `json:"styles"`
	ResolveCases []viewerLayoutResolveCase `json:"resolveCases"`
}

// TestViewerLayoutStylesFixtureIsWellFormed checks the ADR-0247 core-local
// fixture: the two keys, exact lowercase values, defaults within the values,
// and resolve cases that agree with the absent/empty/unknown-means-default rule.
func TestViewerLayoutStylesFixtureIsWellFormed(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "contracts", "viewer-layout-styles", "v1", "fixtures.json"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var fx viewerLayoutStylesFixture
	if err := dec.Decode(&fx); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if fx.ADR != "ADR-0247" || fx.Transport != "clientPrefs / setClientPref" || fx.DefaultRule == "" {
		t.Fatalf("adr %q / transport %q / defaultRule %q", fx.ADR, fx.Transport, fx.DefaultRule)
	}

	wantDefaults := map[string]string{"viewer.home.style": "marquee", "viewer.detail.style": "stage"}
	styles := map[string]viewerLayoutStyle{}
	seenValues := map[string]string{}
	for _, s := range fx.Styles {
		if _, dup := styles[s.Key]; dup {
			t.Fatalf("duplicate key %q", s.Key)
		}
		styles[s.Key] = s
		if want, ok := wantDefaults[s.Key]; !ok || s.Default != want {
			t.Errorf("key %q default %q, want %q", s.Key, s.Default, want)
		}
		if len(s.Values) != 3 || !slices.Contains(s.Values, s.Default) {
			t.Errorf("key %q values %v must be three and include the default", s.Key, s.Values)
		}
		for _, v := range s.Values {
			if v == "" || v != strings.ToLower(strings.TrimSpace(v)) {
				t.Errorf("key %q value %q is not an exact lowercase string", s.Key, v)
			}
			if other, dup := seenValues[v]; dup {
				t.Errorf("value %q used by both %q and %q", v, other, s.Key)
			}
			seenValues[v] = s.Key
		}
	}
	if len(styles) != len(wantDefaults) {
		t.Fatalf("keys %v, want exactly %v", styles, wantDefaults)
	}

	covered := map[string]bool{}
	for _, c := range fx.ResolveCases {
		s, ok := styles[c.Key]
		if !ok {
			t.Errorf("case %q: unknown key %q", c.Name, c.Key)
			continue
		}
		got := s.Default
		if c.Stored != nil && slices.Contains(s.Values, *c.Stored) {
			got = *c.Stored
		}
		if got != c.Want {
			t.Errorf("case %q: resolves to %q, fixture says %q", c.Name, got, c.Want)
		}
		covered[c.Key+"="+c.Want] = true
		if c.Stored == nil {
			covered[c.Key+":absent"] = true
		} else if *c.Stored == "" {
			covered[c.Key+":empty"] = true
		} else if !slices.Contains(s.Values, *c.Stored) {
			covered[c.Key+":unknown"] = true
		}
	}
	for key, s := range styles {
		for _, need := range []string{":absent", ":empty", ":unknown"} {
			if !covered[key+need] {
				t.Errorf("no resolve case for %s%s", key, need)
			}
		}
		for _, v := range s.Values {
			if !covered[key+"="+v] {
				t.Errorf("no resolve case resolving %s to %q", key, v)
			}
		}
	}
}
