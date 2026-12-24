package tagwrite

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
)

// --- UltraStar .txt header updater ---

var ultraStarManagedHeaders = map[string]bool{
	"TITLE":      true,
	"ARTIST":     true,
	"GENRE":      true,
	"LANGUAGE":   true,
	"MP3":        true,
	"AUDIO":      true,
	"VIDEO":      true,
	"COVER":      true,
	"BACKGROUND": true,
}

// UpdateUltraStarHeaders updates UltraStar .txt header fields (#TITLE:, #ARTIST:,
// #GENRE:, #LANGUAGE:, #MP3:/#AUDIO:, #VIDEO:, #COVER:, #BACKGROUND:) while
// preserving UTF-8 encoding, line endings, unrecognized headers, and all note
// lines verbatim.
func UpdateUltraStarHeaders(data []byte, updates map[string]string, opts WriteOptions) ([]byte, error) {
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	norm := make(map[string]string, len(updates))
	clearKeys := make(map[string]bool)
	for k, v := range updates {
		uk := strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(k), "#"))
		if !ultraStarManagedHeaders[uk] {
			continue
		}
		if v == "" {
			if opts.AllowClear {
				clearKeys[uk] = true
			}
			continue
		}
		norm[uk] = v
	}

	raw := strings.ReplaceAll(string(data), "\r\n", "\n")
	hasTrailingNewline := strings.HasSuffix(raw, "\n")
	if hasTrailingNewline {
		raw = strings.TrimSuffix(raw, "\n")
	}
	var lines []string
	if raw != "" {
		lines = strings.Split(raw, "\n")
	}

	written := make(map[string]bool)
	lastHeaderIdx := -1
	inHeaderSection := true
	var outLines []string

	for _, line := range lines {
		if inHeaderSection && strings.HasPrefix(line, "#") {
			if colon := strings.IndexByte(line[1:], ':'); colon > 0 {
				key := strings.ToUpper(line[1 : 1+colon])
				if clearKeys[key] {
					continue
				}
				if newVal, ok := norm[key]; ok {
					outLines = append(outLines, "#"+key+":"+newVal)
					written[key] = true
				} else {
					outLines = append(outLines, line)
				}
				lastHeaderIdx = len(outLines) - 1
				continue
			}
		}
		inHeaderSection = false
		outLines = append(outLines, line)
	}

	var missing []string
	for k := range norm {
		if !written[k] {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		insertAt := lastHeaderIdx + 1
		added := make([]string, 0, len(missing))
		for _, k := range missing {
			added = append(added, "#"+k+":"+norm[k])
		}
		combined := make([]string, 0, len(outLines)+len(added))
		combined = append(combined, outLines[:insertAt]...)
		combined = append(combined, added...)
		combined = append(combined, outLines[insertAt:]...)
		outLines = combined
	}

	out := strings.Join(outLines, eol)
	if hasTrailingNewline || len(outLines) > 0 {
		out += eol
	}
	return []byte(out), nil
}

// --- .cue FILE "..." directive rewriter ---

// RewriteCueFilePaths rewrites FILE "..." directives inside a .cue sheet using
// rewrite(oldPath) -> newPath while preserving all other lines verbatim.
func RewriteCueFilePaths(data []byte, rewrite func(oldPath string) string) ([]byte, bool) {
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	raw := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	changed := false
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		indent := line[:len(line)-len(trimmed)]
		if len(trimmed) < 5 || !strings.EqualFold(trimmed[:5], "FILE ") {
			continue
		}
		rest := strings.TrimLeft(trimmed[5:], " \t")
		if strings.HasPrefix(rest, `"`) {
			endQuote := strings.IndexByte(rest[1:], '"')
			if endQuote < 0 {
				continue
			}
			oldPath := rest[1 : 1+endQuote]
			tail := rest[2+endQuote:]
			newPath := rewrite(oldPath)
			if newPath != "" && newPath != oldPath {
				lines[i] = indent + `FILE "` + newPath + `"` + tail
				changed = true
			}
		} else {
			sp := strings.IndexAny(rest, " \t")
			if sp <= 0 {
				continue
			}
			oldPath := rest[:sp]
			tail := rest[sp:]
			newPath := rewrite(oldPath)
			if newPath != "" && newPath != oldPath {
				lines[i] = indent + `FILE "` + newPath + `"` + tail
				changed = true
			}
		}
	}
	return []byte(strings.Join(lines, eol)), changed
}

// --- .m3u / .m3u8 relative path rewriter ---

// RewriteM3UPaths rewrites non-comment media entry paths in an .m3u/.m3u8
// playlist while preserving #EXTM3U, #EXTINF, comments, and blank lines verbatim.
func RewriteM3UPaths(data []byte, rewrite func(oldPath string) string) ([]byte, bool) {
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	raw := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	changed := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		newPath := rewrite(trimmed)
		if newPath != "" && newPath != trimmed {
			lines[i] = newPath
			changed = true
		}
	}
	return []byte(strings.Join(lines, eol)), changed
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

// RewriteCompanionPaths rewrites internal media references inside a companion
// file (.cue, .m3u/.m3u8, UltraStar .txt, or MP3+G .zip) when the primary
// media file is renamed or moved from oldMediaBase to newMediaBase.
func RewriteCompanionPaths(_ context.Context, root *os.Root, compRel, oldMediaBase, newMediaBase string, opts WriteOptions) ([]byte, bool, error) {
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
	ext := strings.ToLower(path.Ext(clean))
	var updated []byte
	var changed bool
	switch ext {
	case ".cue":
		updated, changed = RewriteCueFilePaths(raw, func(p string) string {
			if strings.EqualFold(path.Base(p), oldMediaBase) {
				if dir := path.Dir(p); dir != "." && dir != "" {
					return path.Join(dir, newMediaBase)
				}
				return newMediaBase
			}
			return p
		})
	case ".m3u", ".m3u8":
		updated, changed = RewriteM3UPaths(raw, func(p string) string {
			if strings.EqualFold(path.Base(p), oldMediaBase) {
				if dir := path.Dir(p); dir != "." && dir != "" {
					return path.Join(dir, newMediaBase)
				}
				return newMediaBase
			}
			return p
		})
	case ".txt":
		updates := map[string]string{}
		upper := strings.ToUpper(string(raw))
		for _, hdr := range []string{"MP3", "AUDIO", "VIDEO"} {
			if strings.Contains(upper, "#"+hdr+":"+strings.ToUpper(oldMediaBase)) {
				updates[hdr] = newMediaBase
			}
		}
		if len(updates) > 0 {
			updated, err = UpdateUltraStarHeaders(raw, updates, opts)
			if err != nil {
				return nil, false, err
			}
			changed = !bytes.Equal(raw, updated)
		}
	case ".zip":
		outerStem := strings.TrimSuffix(newMediaBase, path.Ext(newMediaBase))
		updated, changed, err = SyncMP3GZipBytes(raw, outerStem)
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
