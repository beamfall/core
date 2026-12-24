package tagwrite

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// MediaMove is the move of a media file that a companion names. Paths are
// absolute. The companion may have moved too, so its relative references start
// at OldCompanion's folder until they are rewritten.
type MediaMove struct {
	OldMedia, NewMedia         string
	OldCompanion, NewCompanion string
	// FoldsCase reports that names differing in case alone are one file.
	FoldsCase bool
}

// follow returns what replaces ref, a reference to the moved file. It reports
// false for a reference to anything else, which must stay as it is.
func (m MediaMove) follow(ref string, escapes bool) (string, bool) {
	if strings.Contains(ref, "://") || strings.HasPrefix(ref, "//") || strings.HasPrefix(ref, `\\`) {
		return "", false
	}
	plain := func(name string) string { return name }
	if next, ok := m.followPath(ref, ref, "/", plain); ok {
		return next, true
	}
	if strings.Contains(ref, `\`) && !strings.Contains(path.Base(filepath.ToSlash(m.NewMedia)), `\`) {
		return m.followPath(ref, strings.ReplaceAll(ref, `\`, "/"), `/\`, func(name string) string { return strings.ReplaceAll(name, "/", `\`) })
	}
	if escapes && strings.Contains(ref, "%") && !strings.Contains(strings.ToUpper(ref), "%2F") {
		if text, err := url.PathUnescape(ref); err == nil {
			return m.followPath(ref, text, "/", func(name string) string { return (&url.URL{Path: name}).EscapedPath() })
		}
	}
	return "", false
}

// followPath is follow for one reading of ref: name is the path it stands for,
// seps are its separators, and spell writes a path in the same form.
func (m MediaMove) followPath(ref, name, seps string, spell func(string) string) (string, bool) {
	oldMedia, newMedia := filepath.ToSlash(m.OldMedia), filepath.ToSlash(m.NewMedia)
	absolute := path.IsAbs(name) || filepath.IsAbs(filepath.FromSlash(name))
	in := func(companion, name string) string {
		if absolute {
			return path.Clean(name)
		}
		return path.Join(path.Dir(filepath.ToSlash(companion)), name)
	}
	folder, last := path.Split(name)
	if last == "" || last == "." || last == ".." || !m.same(in(m.OldCompanion, name), oldMedia) {
		return "", false
	}
	base := path.Base(newMedia)
	if m.same(in(m.NewCompanion, folder), path.Dir(newMedia)) {
		kept := ref[:strings.LastIndexAny(ref, seps)+1] // the folder as it was written
		return kept + spell(base), true
	}
	if absolute {
		return spell(newMedia), true
	}
	rel, err := filepath.Rel(filepath.Dir(m.NewCompanion), m.NewMedia)
	if err != nil {
		return "", false
	}
	return spell(filepath.ToSlash(rel)), true
}

// same reports whether two paths name one file. Unicode forms of a name count
// as one, as they do when a companion is matched to its file.
func (m MediaMove) same(a, b string) bool {
	a, b = norm.NFC.String(a), norm.NFC.String(b)
	return a == b || m.FoldsCase && strings.EqualFold(a, b)
}

// mapLines edits the lines of a text. Every line keeps its own ending, and the
// text its byte order mark.
func mapLines(data []byte, edit func(line string) (string, bool)) ([]byte, bool) {
	const mark = "\ufeff"
	text, marked := strings.CutPrefix(string(data), mark)
	var out strings.Builder
	if marked {
		out.WriteString(mark)
	}
	changed := false
	for len(text) > 0 {
		end := strings.IndexAny(text, "\r\n")
		if end < 0 {
			end = len(text)
		}
		line := text[:end]
		if next, ok := edit(line); ok && next != line {
			line, changed = next, true
		}
		out.WriteString(line)
		if end < len(text) {
			out.WriteByte(text[end])
			end++
		}
		text = text[end:]
	}
	if !changed {
		return data, false
	}
	return []byte(out.String()), true
}

// rewriteWithin replaces line[start:end] when rewrite gives another path that
// fits in one line.
func rewriteWithin(line string, start, end int, rewrite func(string) string) (string, bool) {
	old := line[start:end]
	next := rewrite(old)
	if next == "" || next == old || strings.ContainsAny(next, "\r\n") {
		return "", false
	}
	return line[:start] + next + line[end:], true
}

// trimmedSpan is where the text of line[from:] starts and ends without the
// white space around it.
func trimmedSpan(line string, from int) (start, end int) {
	const space = " \t"
	return len(line) - len(strings.TrimLeft(line[from:], space)), max(len(strings.TrimRight(line, space)), from)
}

// --- UltraStar .txt header rewriter ---

// RewriteUltraStarPaths rewrites the headers of an UltraStar .txt that name a
// media file, leaving every other byte alone.
func RewriteUltraStarPaths(data []byte, rewrite func(oldPath string) string) ([]byte, bool) {
	return mapLines(data, func(line string) (string, bool) {
		key, _, found := strings.Cut(line, ":")
		if !found {
			return "", false
		}
		switch strings.ToUpper(strings.TrimSpace(key)) {
		case "#MP3", "#AUDIO", "#VIDEO", "#VOCALS", "#INSTRUMENTAL":
		default:
			return "", false
		}
		start, end := trimmedSpan(line, len(key)+1)
		if start >= end {
			return "", false
		}
		return rewriteWithin(line, start, end, rewrite)
	})
}

// --- .cue FILE "..." directive rewriter ---

// RewriteCueFilePaths rewrites FILE "..." directives inside a .cue sheet using
// rewrite(oldPath) -> newPath, leaving every other byte alone.
func RewriteCueFilePaths(data []byte, rewrite func(oldPath string) string) ([]byte, bool) {
	return mapLines(data, func(line string) (string, bool) {
		at, _ := trimmedSpan(line, 0)
		const word = "FILE"
		if len(line) < at+len(word)+1 || !strings.EqualFold(line[at:at+len(word)], word) || !strings.Contains(" \t", line[at+len(word):at+len(word)+1]) {
			return "", false
		}
		start, end := trimmedSpan(line, at+len(word))
		if start >= end {
			return "", false
		}
		if line[start] == '"' {
			length := strings.IndexByte(line[start+1:], '"')
			if length < 0 {
				return "", false
			}
			return rewriteWithin(line, start+1, start+1+length, func(old string) string {
				if next := rewrite(old); !strings.Contains(next, `"`) { // which a sheet cannot hold
					return next
				}
				return ""
			})
		}
		// The type of the file follows its name.
		space := strings.LastIndexAny(line[start:end], " \t")
		if space < 0 {
			return "", false
		}
		_, end = trimmedSpan(line[:start+space], start)
		return rewriteWithin(line, start, end, func(old string) string {
			next := rewrite(old)
			if next == "" || next == old || strings.Contains(next, `"`) {
				return ""
			}
			return `"` + next + `"`
		})
	})
}

// --- .m3u / .m3u8 path rewriter ---

// RewriteM3UPaths rewrites the entries of an .m3u/.m3u8 playlist, leaving
// #EXTM3U, #EXTINF, comments and every other byte alone.
func RewriteM3UPaths(data []byte, rewrite func(oldPath string) string) ([]byte, bool) {
	return mapLines(data, func(line string) (string, bool) {
		start, end := trimmedSpan(line, 0)
		if start >= end || line[start] == '#' {
			return "", false
		}
		return rewriteWithin(line, start, end, func(old string) string {
			next := rewrite(old)
			if next != strings.TrimRight(next, " \t") {
				return "" // Players drop the space, so no entry can name this file.
			}
			if strings.HasPrefix(next, "#") || next != strings.TrimLeft(next, " \t") {
				return "./" + next // Else it reads as a comment, or without the space.
			}
			return next
		})
	})
}

// --- .zip MP3+G internal stem syncer ---

// ErrInvalidMP3GZip is returned when an MP3+G zip fails structural validation.
var ErrInvalidMP3GZip = errors.New("tagwrite: invalid MP3+G zip archive")

var mp3gAudioExts = map[string]bool{
	".mp3":  true,
	".ogg":  true,
	".flac": true,
	".wav":  true,
	".m4a":  true,
}

// SyncMP3GZipBytes validates an MP3+G zip archive (exactly 1 audio file + 1 valid
// size%24==0 .cdg file, no nested directories) and rewrites the internal entry
// names to match outerStem. Returns (newBytes, changed, err).
func SyncMP3GZipBytes(data []byte, outerStem string) ([]byte, bool, error) {
	if outerStem == "" || strings.ContainsAny(outerStem, `/\`) {
		return nil, false, fmt.Errorf("%w: invalid outer stem %q", ErrInvalidMP3GZip, outerStem)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, false, fmt.Errorf("%w: open zip: %v", ErrInvalidMP3GZip, err)
	}
	var audioFile, cdgFile *zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || strings.ContainsAny(f.Name, `/\`) {
			return nil, false, fmt.Errorf("%w: nested directory or path entry %q not allowed", ErrInvalidMP3GZip, f.Name)
		}
		ext := strings.ToLower(path.Ext(f.Name))
		switch {
		case ext == ".cdg":
			if cdgFile != nil {
				return nil, false, fmt.Errorf("%w: multiple .cdg entries", ErrInvalidMP3GZip)
			}
			cdgFile = f
		case mp3gAudioExts[ext]:
			if audioFile != nil {
				return nil, false, fmt.Errorf("%w: multiple audio entries", ErrInvalidMP3GZip)
			}
			audioFile = f
		default:
			return nil, false, fmt.Errorf("%w: unexpected entry %q", ErrInvalidMP3GZip, f.Name)
		}
	}
	if audioFile == nil || cdgFile == nil {
		return nil, false, fmt.Errorf("%w: expected exactly 1 audio and 1 .cdg entry", ErrInvalidMP3GZip)
	}

	// Read and validate .cdg payload: non-empty and 24-byte packet aligned.
	cdgBytes, err := readZipEntryBounded(cdgFile, 64<<20)
	if err != nil {
		return nil, false, fmt.Errorf("%w: read .cdg: %v", ErrInvalidMP3GZip, err)
	}
	if len(cdgBytes) == 0 || len(cdgBytes)%24 != 0 {
		return nil, false, fmt.Errorf("%w: invalid .cdg size %d (must be >0 and multiple of 24)", ErrInvalidMP3GZip, len(cdgBytes))
	}

	wantAudioName := outerStem + path.Ext(audioFile.Name)
	wantCDGName := outerStem + ".cdg"
	if audioFile.Name == wantAudioName && cdgFile.Name == wantCDGName {
		return data, false, nil
	}

	audioBytes, err := readZipEntryBounded(audioFile, 256<<20)
	if err != nil {
		return nil, false, fmt.Errorf("%w: read audio: %v", ErrInvalidMP3GZip, err)
	}

	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	entries := []struct {
		src  *zip.File
		name string
		data []byte
	}{
		{src: audioFile, name: wantAudioName, data: audioBytes},
		{src: cdgFile, name: wantCDGName, data: cdgBytes},
	}
	for _, e := range entries {
		hdr := e.src.FileHeader
		hdr.Name = e.name
		w, err := zw.CreateHeader(&hdr)
		if err != nil {
			_ = zw.Close()
			return nil, false, err
		}
		if _, err := w.Write(e.data); err != nil {
			_ = zw.Close()
			return nil, false, err
		}
	}
	if err := zw.SetComment(zr.Comment); err != nil {
		return nil, false, err
	}
	if err := zw.Close(); err != nil {
		return nil, false, err
	}
	return out.Bytes(), true, nil
}

func readZipEntryBounded(f *zip.File, maxBytes int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("zip entry exceeds size limit")
	}
	return data, nil
}

// SyncMP3GZip atomically rewrites an MP3+G .zip file inside root so its internal
// audio and .cdg entry stems match the outer .zip filename stem.
func SyncMP3GZip(root *os.Root, zipRel string, opts WriteOptions) (bool, error) {
	if root == nil {
		return false, errors.New("tagwrite: nil os.Root")
	}
	clean := path.Clean(strings.ReplaceAll(zipRel, "\\", "/"))
	id, err := StatIdentity(root, clean)
	if err != nil {
		return false, err
	}
	raw, err := root.ReadFile(clean)
	if err != nil {
		return false, err
	}
	base := path.Base(clean)
	outerStem := strings.TrimSuffix(base, path.Ext(base))
	updated, changed, err := SyncMP3GZipBytes(raw, outerStem)
	if err != nil || !changed {
		return changed, err
	}
	if _, err := AtomicWriteFile(root, clean, updated, &id, opts); err != nil {
		return false, err
	}
	return true, nil
}

// RewriteCompanionPaths rewrites the references to a moved media file inside a
// companion (.cue, .m3u/.m3u8, UltraStar .txt), and the names inside an MP3+G
// .zip. compRel is where the companion is now, within root. Every reference to
// another file stays as it is. It returns the text that it replaced.
func RewriteCompanionPaths(_ context.Context, root *os.Root, compRel string, move MediaMove, opts WriteOptions) ([]byte, bool, error) {
	if root == nil {
		return nil, false, errors.New("tagwrite: nil os.Root")
	}
	clean := path.Clean(strings.ReplaceAll(compRel, "\\", "/"))
	id, err := StatIdentity(root, clean)
	if err != nil {
		return nil, false, err
	}
	if id.Size > maxTagWriteFileBytes {
		return nil, false, fmt.Errorf("%w: companion size %d exceeds max %d bytes", ErrMutationRefused, id.Size, maxTagWriteFileBytes)
	}
	raw, err := root.ReadFile(clean)
	if err != nil {
		return nil, false, err
	}
	legacyText := !utf8.Valid(raw)
	follow := func(escapes bool) func(string) string {
		return func(ref string) string {
			next, ok := move.follow(ref, escapes)
			if !ok || legacyText && isASCII(ref) && !isASCII(next) {
				return ref // The text is in an encoding that nothing here names.
			}
			return next
		}
	}
	var updated []byte
	var changed bool
	switch strings.ToLower(path.Ext(clean)) {
	case ".cue":
		updated, changed = RewriteCueFilePaths(raw, follow(false))
	case ".m3u", ".m3u8":
		updated, changed = RewriteM3UPaths(raw, follow(true))
	case ".txt":
		updated, changed = RewriteUltraStarPaths(raw, follow(false))
	case ".zip":
		newBase := filepath.Base(move.NewMedia)
		updated, changed, err = SyncMP3GZipBytes(raw, strings.TrimSuffix(newBase, filepath.Ext(newBase)))
		if err != nil {
			return nil, false, err
		}
	default:
		return nil, false, nil
	}
	if !changed {
		return nil, false, nil
	}
	if _, err := AtomicWriteFile(root, clean, updated, &id, opts); err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

func isASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r >= utf8.RuneSelf })
}
