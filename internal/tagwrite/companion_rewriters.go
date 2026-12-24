package tagwrite

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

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

// RewriteZipStem renames the entries of an MP3+G .zip within root to stem. It
// returns the bytes that it replaced.
func RewriteZipStem(root *os.Root, zipRel, stem string, opts WriteOptions) ([]byte, bool, error) {
	clean, raw, id, err := readCompanion(root, zipRel)
	if err != nil {
		return nil, false, err
	}
	updated, changed, err := SyncMP3GZipBytes(raw, stem)
	if err != nil || !changed {
		return nil, false, err
	}
	if _, err := AtomicWriteFile(root, clean, updated, &id, opts); err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

func readCompanion(root *os.Root, rel string) (clean string, raw []byte, id FileIdentity, err error) {
	if root == nil {
		return "", nil, id, errors.New("tagwrite: nil os.Root")
	}
	clean = path.Clean(strings.ReplaceAll(rel, "\\", "/"))
	if id, err = StatIdentity(root, clean); err != nil {
		return "", nil, id, err
	}
	if id.Size > maxTagWriteFileBytes {
		return "", nil, id, fmt.Errorf("%w: companion size %d exceeds max %d bytes", ErrMutationRefused, id.Size, maxTagWriteFileBytes)
	}
	raw, err = root.ReadFile(clean)
	return clean, raw, id, err
}

func isASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r >= utf8.RuneSelf })
}
