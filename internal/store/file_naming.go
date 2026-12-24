package store

import (
	"strings"

	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/filetemplate"
)

// fileOpSkip is the file plan action for an item the naming preset has no name
// for. It keeps its current name.
const fileOpSkip = "skip"

const fileSkipReason = "the naming preset has no name for this item; it keeps its current name"

// organizeNaming names Media for one organize template. A preset's template
// selects as that preset does, through its alternatives and conditions; any
// other template is rendered as written.
type organizeNaming struct {
	tmpl   *filetemplate.Template
	preset *sdk.PresetRenderer // nil: render tmpl
}

func newOrganizeNaming(spec *sdk.FileManagementSpec, chosenPresetID, template string, inPlace bool) (organizeNaming, error) {
	tmpl, err := parseOrganizeTemplate(template)
	if err != nil {
		return organizeNaming{}, err
	}
	naming := organizeNaming{tmpl: tmpl}
	id, ok := presetForTemplate(spec, chosenPresetID, template, inPlace)
	if !ok {
		return naming, nil
	}
	renderer, err := spec.PresetRenderer(id)
	if err != nil {
		return organizeNaming{}, ValidationError(err.Error())
	}
	if renderer.Selects() {
		naming.preset = renderer
	}
	return naming, nil
}

// presetForTemplate returns the preset a template came from. A rename in place
// may send a preset's file name without its folders. Presets can share either,
// so the Library's chosen preset wins, then the default, then the first.
func presetForTemplate(spec *sdk.FileManagementSpec, chosenPresetID, template string, inPlace bool) (string, bool) {
	if spec == nil {
		return "", false
	}
	id, best := "", 0
	for _, p := range spec.Presets {
		name := strings.TrimSpace(p.Template[strings.LastIndex(p.Template, "/")+1:])
		if p.Template != template && (!inPlace || name != template) {
			continue
		}
		rank := 1
		if p.Default {
			rank = 2
		}
		if p.ID == chosenPresetID {
			rank = 3
		}
		if rank > best {
			id, best = p.ID, rank
		}
	}
	return id, best > 0
}

func (n organizeNaming) tokens() []filetemplate.Token {
	if n.preset != nil {
		return n.preset.Tokens()
	}
	return n.tmpl.Tokens()
}

// render returns the relative path for one file, or "" to leave it out of the
// plan. skipped reports that the preset has no name for it.
func (n organizeNaming) render(c filetemplate.Context) (rel string, skipped bool) {
	if n.preset != nil {
		res, ok := n.preset.Render(c)
		return res.Path, !ok
	}
	res := n.tmpl.Render(c)
	if res.MissingRequired {
		return "", false
	}
	return res.Path, false
}
