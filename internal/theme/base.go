package theme

// The completed base palettes of spec §4.1: the token themes cinema (dark) and
// workbench (light) from design-token release TokenRelease, with the roles a
// base lacks taken from their siblings and put through the §7 repair once. The
// golden-vector test checks them against the vectors' "base" object.
var basePalettes = map[string]map[string]string{
	"dark": {
		"bg-root":          "#070c10",
		"bg-surface":       "#0f171d",
		"bg-raised":        "#18232b",
		"bg-overlay":       "#070c10e0",
		"line":             "#31414a",
		"line-soft":        "#ffffff1a",
		"border-strong":    "#55666f",
		"text":             "#eef6f8",
		"text-muted":       "#9bb0ba",
		"accent":           "#e6be68",
		"accent-ink":       "#070c10",
		"accent-on-light":  "#e6be68",
		"focus-ring":       "#e6be68eb",
		"state-direct":     "#52bc7f",
		"state-remote":     "#6f8fc9",
		"state-restricted": "#bd81c5",
		"state-warning":    "#f2943c",
		"state-danger":     "#d96e63",
	},
	"light": {
		"bg-root":          "#f3f7f9",
		"bg-surface":       "#f8fbfc",
		"bg-raised":        "#fcfeff",
		"bg-overlay":       "#f8fbfcf0",
		"line":             "#7b929e",
		"line-soft":        "#1733401a",
		"border-strong":    "#657f8b",
		"text":             "#162128",
		"text-muted":       "#52656f",
		"accent":           "#b1832c",
		"accent-ink":       "#070c10",
		"accent-on-light":  "#806118",
		"focus-ring":       "#806118d1",
		"state-direct":     "#267d4f",
		"state-remote":     "#3f619e",
		"state-restricted": "#8f5a97",
		"state-warning":    "#a85a19",
		"state-danger":     "#b8453a",
	},
}

// basePalette returns a fresh copy of one scheme's base.
func basePalette(scheme string) palette {
	p := palette{}
	for role, value := range basePalettes[scheme] {
		c, ok := parseHex(value)
		if !ok {
			panic("theme: malformed base colour " + value)
		}
		p[role] = c
	}
	return p
}
