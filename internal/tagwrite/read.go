package tagwrite

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/beamfall/core/internal/photometa"
)

// ReadTags reads on-disk embedded or sidecar tags from relPath inside root.
// For proprietary camera RAW files, it checks for an accompanying .xmp sidecar
// (<stem>.xmp or <file>.xmp) without mutating the RAW file.
// Text that is not UTF-8 is read as a scan reads it.
func ReadTags(root *os.Root, relPath string) (map[string][]string, string, error) {
	raw, format, err := readRawTags(root, relPath)
	return decodeLegacyTags(raw), format, err
}

func readRawTags(root *os.Root, relPath string) (map[string][]string, string, error) {
	if root == nil {
		return nil, "", errors.New("tagwrite: nil os.Root")
	}
	clean := path.Clean(strings.ReplaceAll(relPath, "\\", "/"))
	if clean == "." || clean == "" || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") {
		return nil, "", fmt.Errorf("%w: invalid relative path %q", ErrMutationRefused, relPath)
	}
	if IsProprietaryRAW(clean) {
		for _, candidate := range []string{XMPSidecarPath(clean, "stem"), XMPSidecarPath(clean, "full")} {
			id, err := StatIdentity(root, candidate)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, "xmp", err
			}
			if id.Size > maxSidecar {
				return nil, "xmp", ErrMutationRefused
			}
			data, err := root.ReadFile(candidate)
			if err != nil {
				return nil, "xmp", err
			}
			tags, pErr := ParseXMPPacket(data)
			return tags, "xmp", pErr
		}
		return map[string][]string{}, strings.TrimPrefix(strings.ToLower(path.Ext(clean)), "."), nil
	}

	ext := strings.ToLower(path.Ext(clean))
	format := strings.TrimPrefix(ext, ".")
	info, err := root.Lstat(clean)
	if err != nil {
		return nil, format, err
	}
	if !info.Mode().IsRegular() {
		return nil, format, fmt.Errorf("%w: target %q is not a regular file", ErrMutationRefused, clean)
	}
	switch format {
	case "mkv", "mka", "mks", "webm":
		f, err := root.Open(clean)
		if err != nil {
			return nil, format, err
		}
		defer f.Close()
		tags, err := readMKVTags(f)
		return tags, format, err
	}
	if info.Size() > maxTagWriteFileBytes {
		return nil, format, fmt.Errorf("%w: file size %d exceeds max %d bytes", ErrMutationRefused, info.Size(), maxTagWriteFileBytes)
	}
	if isCreatableSidecarFormat(format) && info.Size() > maxSidecar {
		return nil, format, fmt.Errorf("%w: sidecar exceeds %d bytes", ErrMutationRefused, maxSidecar)
	}
	data, err := root.ReadFile(clean)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, format, err
		}
		return nil, format, err
	}

	switch format {
	case "mp3", "wav", "aiff", "aif":
		tags, _, _, rErr := ReadID3(data, "."+format)
		return tags, format, rErr
	case "flac":
		tags, _, rErr := ReadFLAC(data)
		return tags, format, rErr
	case "mp4", "m4a", "m4b", "m4v", "mov":
		tags, _, rErr := ReadMP4(data)
		return tags, format, rErr
	case "jpg", "jpeg", "png", "webp":
		xmpBytes, eErr := photometa.ExtractXMPBytes(data)
		if eErr != nil {
			return nil, format, eErr
		}
		if len(xmpBytes) == 0 {
			return map[string][]string{}, format, nil
		}
		tags, pErr := ParseXMPPacket(xmpBytes)
		return tags, format, pErr
	case "nfo":
		if len(bytes.TrimSpace(data)) == 0 {
			return map[string][]string{}, format, nil
		}
		blocks, rErr := ReadNFO(data)
		if rErr != nil {
			return nil, format, rErr
		}
		return NFOTags(blocks), format, nil
	case "lrc":
		return ReadLRC(data), format, nil
	case "json", "abs-json":
		tags, rErr := ReadJSONSidecar(data)
		return tags, format, rErr
	case "opf":
		tags, rErr := ReadOPF(data)
		return tags, format, rErr
	case "xmp":
		tags, rErr := ParseXMPPacket(data)
		return tags, format, rErr
	default:
		return nil, format, fmt.Errorf("%w: unsupported read format %q", ErrMutationRefused, format)
	}
}
