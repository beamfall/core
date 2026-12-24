package tagwrite

import (
	"bytes"
	"encoding/binary"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

// MediaMoves holds files that move together, by the absolute path each had. A
// list follows all of them at once, so a name one file leaves and another takes
// is no trouble.
type MediaMoves struct {
	exact, folded map[string]mediaMove
	// loose finds a file by the ASCII parts of its path alone.
	loose map[string]mediaMove
}

type mediaMove struct {
	old, new string
	// foldsCase reports that names differing in case alone are one file.
	foldsCase bool
}

// Add records that the file at from goes to to.
func (m *MediaMoves) Add(from, to string, foldsCase bool) {
	if m.exact == nil {
		m.exact, m.folded, m.loose = map[string]mediaMove{}, map[string]mediaMove{}, map[string]mediaMove{}
	}
	move := mediaMove{old: from, new: to, foldsCase: foldsCase}
	key := pathKey(from)
	m.exact[key] = move
	if foldsCase {
		m.folded[foldPath(key)] = move
	}
	if !isASCII(key) {
		m.loose[loosePath(key)] = move
	}
}

// Len is the number of files that move.
func (m *MediaMoves) Len() int { return len(m.exact) }

func (m *MediaMoves) find(name string) (mediaMove, bool) {
	key := pathKey(name)
	if move, ok := m.exact[key]; ok {
		return move, true
	}
	move, ok := m.folded[foldPath(key)]
	return move, ok
}

// pathKey spells a path in one way. Unicode forms of a name count as one, as
// they do when a companion is matched to its file.
func pathKey(name string) string { return norm.NFC.String(path.Clean(filepath.ToSlash(name))) }

func foldPath(key string) string { return strings.ToLower(strings.ToUpper(key)) }

// loosePath replaces each run of other bytes than ASCII with one mark.
func loosePath(name string) string {
	var out strings.Builder
	marked := false
	for i := range len(name) {
		if name[i] < utf8.RuneSelf {
			out.WriteByte(name[i])
			marked = false
		} else if !marked {
			out.WriteByte(0)
			marked = true
		}
	}
	return strings.ToLower(out.String())
}

// ListEdit is what a set of moves does to a list of files.
type ListEdit struct {
	Original, Text []byte
	// Followed are the old paths of the files whose entries changed, and Stale
	// those whose entries the list cannot hold under the new name.
	Followed, Stale []string
}

// Changed reports whether the list gets another text.
func (e ListEdit) Changed() bool { return !bytes.Equal(e.Original, e.Text) }

// HoldsFileList reports whether EditList knows the form of a file.
func HoldsFileList(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".cue", ".m3u", ".m3u8", ".txt":
		return true
	}
	return false
}

// EditList points the entries of a list (.cue, .m3u, .m3u8 or UltraStar .txt)
// at where the files of moves went. The list itself goes from oldList to
// newList, both absolute, and its relative entries start at the folder of the
// first. Every entry for another file stays as it is.
func EditList(data []byte, oldList, newList string, moves *MediaMoves) ListEdit {
	edit := ListEdit{Original: data, Text: data}
	text, encode := decodeUTF16List(data)
	refs := listRefs{moves: moves, oldList: oldList, newList: newList, legacy: !utf8.Valid(text), edit: &edit}
	var changed bool
	switch strings.ToLower(filepath.Ext(oldList)) {
	case ".cue":
		refs.holds = func(name string) bool { return !strings.Contains(name, `"`) }
		text, changed = RewriteCueFilePaths(text, refs.rewrite)
	case ".m3u", ".m3u8":
		refs.escapes = true
		refs.holds = func(name string) bool { return name == strings.TrimRight(name, " \t") }
		text, changed = RewriteM3UPaths(text, refs.rewrite)
	case ".txt":
		refs.holds = func(name string) bool { return name == strings.Trim(name, " \t") }
		text, changed = RewriteUltraStarPaths(text, refs.rewrite)
	}
	if changed {
		edit.Text = encode(text)
	}
	for _, files := range []*[]string{&edit.Followed, &edit.Stale} {
		slices.Sort(*files)
		*files = slices.Compact(*files)
	}
	return edit
}

// ReadListEdit is EditList for the file at rel within root, which stays as it is.
func ReadListEdit(root *os.Root, rel, oldList, newList string, moves *MediaMoves) (ListEdit, error) {
	_, raw, _, err := readCompanion(root, rel)
	if err != nil {
		return ListEdit{}, err
	}
	return EditList(raw, oldList, newList, moves), nil
}

// RewriteList writes the text that edit gives for the one at rel within root.
// It returns the text that was there, and the new one.
func RewriteList(root *os.Root, rel string, edit func(text []byte) ListEdit, opts WriteOptions) (ListEdit, error) {
	clean, raw, id, err := readCompanion(root, rel)
	if err != nil {
		return ListEdit{}, err
	}
	next := edit(raw)
	if bytes.Equal(raw, next.Text) {
		return next, nil
	}
	_, err = AtomicWriteFile(root, clean, next.Text, &id, opts)
	return next, err
}

// decodeUTF16List returns the UTF-8 form of a text whose byte order mark says that
// it is UTF-16, and how to turn it back. Any other text stays as it is.
func decodeUTF16List(data []byte) (text []byte, encode func([]byte) []byte) {
	same := func(text []byte) []byte { return text }
	var order interface {
		binary.ByteOrder
		binary.AppendByteOrder
	}
	switch {
	case len(data)%2 != 0:
		return data, same
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		order = binary.LittleEndian
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		order = binary.BigEndian
	default:
		return data, same
	}
	units := make([]uint16, 0, len(data)/2)
	for i := 0; i < len(data); i += 2 {
		units = append(units, order.Uint16(data[i:]))
	}
	encode = func(text []byte) []byte {
		var out []byte
		for _, unit := range utf16.Encode([]rune(string(text))) {
			out = order.AppendUint16(out, unit)
		}
		return out
	}
	if text = []byte(string(utf16.Decode(units))); !bytes.Equal(encode(text), data) {
		return data, same
	}
	return text, encode
}

// listRefs answers for the entries of one list.
type listRefs struct {
	moves            *MediaMoves
	oldList, newList string
	// legacy marks a text in an encoding that nothing here names.
	legacy, escapes bool
	// holds reports whether the form of the list can hold a name.
	holds func(string) bool
	edit  *ListEdit
}

// rewrite returns what replaces ref, or ref itself when it must stay.
func (l *listRefs) rewrite(ref string) string {
	next, move, ok := l.follow(ref)
	if !ok && l.legacy && !utf8.ValidString(ref) {
		if next, move, ok = l.followLegacy(ref); !ok {
			return ref
		}
	}
	if !ok || next == ref {
		return ref
	}
	if next == "" || l.legacy && isASCII(ref) && !isASCII(next) || !l.holds(next) || strings.ContainsAny(next, "\r\n") {
		l.edit.Stale = append(l.edit.Stale, move.old)
		return ref
	}
	l.edit.Followed = append(l.edit.Followed, move.old)
	return next
}

// followLegacy is follow for an entry in an unknown encoding. Its text is
// certain only when the new name is ASCII, so next is empty for any other.
func (l *listRefs) followLegacy(ref string) (next string, move mediaMove, ok bool) {
	const seps = `/\`
	text, err := charmap.Windows1252.NewDecoder().String(ref)
	if err == nil {
		if next, move, ok = l.follow(text); ok {
			kept := text[:strings.LastIndexAny(text, seps)+1]
			if name, same := strings.CutPrefix(next, kept); same && isASCII(name) {
				return ref[:strings.LastIndexAny(ref, seps)+1] + name, move, true
			}
			if isASCII(next) {
				return next, move, true
			}
			return "", move, true
		}
	}
	for _, name := range []string{ref, strings.ReplaceAll(ref, `\`, "/")} {
		if move, ok = l.moves.loose[loosePath(inFolderOf(l.oldList, name))]; ok {
			return "", move, true
		}
	}
	return "", mediaMove{}, false
}

// follow returns what replaces ref, a reference to a file that moves. It
// reports false for a reference to anything else.
func (l *listRefs) follow(ref string) (string, mediaMove, bool) {
	if strings.Contains(ref, "://") || strings.HasPrefix(ref, "//") || strings.HasPrefix(ref, `\\`) {
		return "", mediaMove{}, false
	}
	plain := func(name string) string { return name }
	if next, move, ok := l.followPath(ref, ref, "/", plain); ok {
		return next, move, true
	}
	if strings.Contains(ref, `\`) {
		next, move, ok := l.followPath(ref, strings.ReplaceAll(ref, `\`, "/"), `/\`, func(name string) string { return strings.ReplaceAll(name, "/", `\`) })
		if ok && strings.Contains(path.Base(filepath.ToSlash(move.new)), `\`) {
			next = "" // The entry would name a folder.
		}
		return next, move, ok
	}
	if l.escapes && strings.Contains(ref, "%") && !strings.Contains(strings.ToUpper(ref), "%2F") {
		if text, err := url.PathUnescape(ref); err == nil {
			return l.followPath(ref, text, "/", func(name string) string { return (&url.URL{Path: name}).EscapedPath() })
		}
	}
	return "", mediaMove{}, false
}

// followPath is follow for one reading of ref: name is the path it stands for,
// seps are its separators, and spell writes a path in the same form.
func (l *listRefs) followPath(ref, name, seps string, spell func(string) string) (string, mediaMove, bool) {
	folder, last := path.Split(name)
	if last == "" || last == "." || last == ".." {
		return "", mediaMove{}, false
	}
	move, ok := l.moves.find(inFolderOf(l.oldList, name))
	if !ok {
		return "", mediaMove{}, false
	}
	newMedia := filepath.ToSlash(move.new)
	base := path.Base(newMedia)
	from, to := pathKey(inFolderOf(l.newList, folder)), pathKey(path.Dir(newMedia))
	if from == to || move.foldsCase && foldPath(from) == foldPath(to) {
		kept := ref[:strings.LastIndexAny(ref, seps)+1] // the folder as it was written
		return kept + spell(base), move, true
	}
	if path.IsAbs(name) || filepath.IsAbs(filepath.FromSlash(name)) {
		return spell(newMedia), move, true
	}
	rel, err := filepath.Rel(filepath.Dir(l.newList), move.new)
	if err != nil {
		return "", move, true
	}
	return spell(filepath.ToSlash(rel)), move, true
}

// inFolderOf returns the path that name stands for in a list.
func inFolderOf(list, name string) string {
	if path.IsAbs(name) || filepath.IsAbs(filepath.FromSlash(name)) {
		return path.Clean(name)
	}
	return path.Join(path.Dir(filepath.ToSlash(list)), name)
}
