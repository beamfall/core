package store

import (
	"strconv"
	"strings"

	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/filetemplate"
)

// fileOpSkip is the file plan action for an item that keeps its current name,
// because the naming preset has none for it or its new name is taken.
const fileOpSkip = "skip"

const fileSkipReason = "the naming preset has no name for this item; it keeps its current name"

const fileTargetTakenReason = "it keeps its current name, because another file already has or takes the name "

const fileFolderReason = "it describes this folder, not the items that leave it, so it stays here"

const fileMisreadReason = "a scan would read the preset's name for this item as a different item; it keeps its current name"

// parsedIdentity is what a file's path says it is.
type parsedIdentity struct {
	class       string
	hasSequence bool // the number itself can be corrected apart from the file
	index       int
	indexEnd    int
}

func identityOf(parsed sdk.ParsedMedia) (identity parsedIdentity, part int) {
	identity = parsedIdentity{class: parsed.Class, hasSequence: parsed.Sequence != ""}
	if parsed.PartGroup != "" {
		return identity, parsed.Index
	}
	identity.index, identity.indexEnd = parsed.Index, parsed.IndexEnd
	return identity, 0
}

// nameKeepsIdentity reports whether a scan reads newPath as the item the
// catalog holds: the class and numbers in fields, the same part, and still a
// year if oldPath carries one. A value the catalog took from elsewhere may
// instead match what oldPath already says, so a rename never makes the reading
// worse.
func nameKeepsIdentity(parse func(path string) (sdk.ParsedMedia, bool), oldPath, newPath string, fields map[string]string, part int) bool {
	number := func(name string) int {
		n, _ := strconv.Atoi(fields[name])
		return n
	}
	renamed, renamedOK := parse(newPath)
	current, currentOK := parse(oldPath)
	if !renamedOK {
		return !currentOK
	}
	got, gotPart := identityOf(renamed)
	was, wasPart := identityOf(current)
	if wasPart > 0 {
		part = wasPart
	}
	return gotPart == part && (renamed.Year > 0 || current.Year == 0) &&
		(got.class == fields["class"] || got.class == was.class) &&
		(got.hasSequence == (fields["sequence"] != "") || got.hasSequence == was.hasSequence) &&
		(got.index == number("index") || got.index == was.index) &&
		(got.indexEnd == number("index-end") || got.indexEnd == was.indexEnd)
}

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
