package conformance

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/manifest"
)

// The canonical brand accent comes from the web app's generated copy of the
// design-system tokens (internal/web/app/scripts/generate-theme-tokens.mjs, whose
// --check mode tools/gate/design-token-drift.mjs runs against the design-system
// release): the default preset's resolved dark accent, emitted into
// tokens-preset.css (--theme-dark-accent) and into theme.generated.ts, matching
// the canonical --beam-gold-500 primitive in tokens.css.
const (
	designTokensFile        = embeddedWebClientSrcDir + "/styles/tokens.css"
	designPresetTokensFile  = embeddedWebClientSrcDir + "/styles/tokens-preset.css"
	generatedThemeFile      = embeddedWebClientSrcDir + "/lib/theme/theme.generated.ts"
	navOverridePageFile     = embeddedWebClientSrcDir + "/areas/console/sections/NavOverridePage.tsx"
	brandAccentPrimitiveVar = "beam-gold-500"
	defaultAccentRoleVar    = "theme-dark-accent"
)

// TestThemeAccentDefaultMatchesBrandToken fails when core's default theme
// accent, the web app's default accent and the design-system brand accent
// (the default preset's dark accent, which is --beam-gold-500) drift apart (CORE-1174).
func TestThemeAccentDefaultMatchesBrandToken(t *testing.T) {
	tokens, err := os.ReadFile(designTokensFile)
	if err != nil {
		t.Fatalf("read %s: %v", designTokensFile, err)
	}
	presetTokens, err := os.ReadFile(designPresetTokensFile)
	if err != nil {
		t.Fatalf("read %s: %v", designPresetTokensFile, err)
	}
	brand := cssVar(rootBlocks(t, designPresetTokensFile, string(presetTokens)), defaultAccentRoleVar)
	if brand == "" {
		t.Fatalf("%s :root has no --%s", designPresetTokensFile, defaultAccentRoleVar)
	}
	if primitive := cssVar(rootBlocks(t, designTokensFile, string(tokens)), brandAccentPrimitiveVar); !strings.EqualFold(primitive, brand) {
		t.Fatalf("%s :root --%s = %q, want %s :root --%s %q; update brandAccentPrimitiveVar if the brand accent moved",
			designPresetTokensFile, defaultAccentRoleVar, brand, designTokensFile, brandAccentPrimitiveVar, primitive)
	}

	if !strings.EqualFold(manifest.DefaultAccentColor, brand) {
		t.Errorf("manifest.DefaultAccentColor = %q, want brand accent %q from %s", manifest.DefaultAccentColor, brand, designPresetTokensFile)
	}

	generated, err := os.ReadFile(generatedThemeFile)
	if err != nil {
		t.Fatalf("read %s: %v", generatedThemeFile, err)
	}
	m := regexp.MustCompile(`export const THEME_DEFAULT_ACCENT = "(#[0-9a-fA-F]{6})";`).FindSubmatch(generated)
	if m == nil {
		t.Fatalf("%s: THEME_DEFAULT_ACCENT constant not found", generatedThemeFile)
	}
	if web := string(m[1]); !strings.EqualFold(web, brand) {
		t.Errorf("web THEME_DEFAULT_ACCENT = %q, want brand accent %q from %s", web, brand, designPresetTokensFile)
	}

	page, err := os.ReadFile(navOverridePageFile)
	if err != nil {
		t.Fatalf("read %s: %v", navOverridePageFile, err)
	}
	if !strings.Contains(string(page), "const DEFAULT_ACCENT = THEME_DEFAULT_ACCENT;") {
		t.Errorf("%s: DEFAULT_ACCENT must be the generated THEME_DEFAULT_ACCENT", navOverridePageFile)
	}
}

// rootBlocks joins the bodies of the top-level `:root { ... }` blocks in a stylesheet.
func rootBlocks(t *testing.T, path, css string) string {
	t.Helper()
	var bodies []string
	for _, m := range regexp.MustCompile(`(?m)^:root\s*\{([^}]*)\}`).FindAllStringSubmatch(css, -1) {
		bodies = append(bodies, m[1])
	}
	if len(bodies) == 0 {
		t.Fatalf("%s has no :root block", path)
	}
	return strings.Join(bodies, "\n")
}

func cssVar(block, name string) string {
	m := regexp.MustCompile(`--` + regexp.QuoteMeta(name) + `:\s*([^;]+);`).FindStringSubmatch(block)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[1])
}
