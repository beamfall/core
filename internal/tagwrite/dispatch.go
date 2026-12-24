package tagwrite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/beamfall/core/internal/photometa"
)

const maxTagWriteFileBytes int64 = 256 << 20 // 256 MiB in-memory tag-writeback cap

// WriteTags is the unified safe writeback entry point. It enforces safety guards
// (RAW -> .xmp redirect, .aae/.cdg refusal), captures a PriorTagSnapshot, writes
// through the format-appropriate pure-Go writer (or MKV ffmpeg fallback), and
// commits atomically inside req.Root with TOCTOU verification.
func WriteTags(ctx context.Context, req TagWriteRequest) (*TagWriteResult, error) {
	if req.Root == nil {
		return nil, errors.New("tagwrite: nil os.Root")
	}
	targetPath, redirected, err := ResolveWriteTarget(req.RelPath, req.Options)
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(path.Ext(targetPath))
	format := strings.ToLower(strings.TrimPrefix(req.SidecarFormat, "."))
	if format == "" {
		format = strings.TrimPrefix(ext, ".")
	}

	switch format {
	case "mkv", "mka", "mks", "webm":
		res, err := WriteMKVTags(ctx, req.Root, targetPath, req.Tags, req.Options, req.MKVRunner)
		if err != nil {
			return nil, err
		}
		res.RedirectedToSidecar = redirected
		return res, nil
	}

	// Read existing file if present (sidecars may be newly created).
	var expected *FileIdentity
	var origBytes []byte
	id, statErr := StatIdentity(req.Root, targetPath)
	switch {
	case statErr == nil:
		if id.Size > maxTagWriteFileBytes {
			return nil, fmt.Errorf("%w: file size %d exceeds max %d bytes", ErrMutationRefused, id.Size, maxTagWriteFileBytes)
		}
		expected = &id
		origBytes, err = req.Root.ReadFile(targetPath)
		if err != nil {
			return nil, err
		}
	case !req.RequireExisting && errors.Is(statErr, fs.ErrNotExist) && isCreatableSidecarFormat(format):
		// New sidecar file: expected remains nil.
	default:
		return nil, statErr
	}

	ctx, cancel := withFileDeadline(ctx, id.Size)
	defer cancel()
	updatedBytes, prior, newTags, err := updateContent(origBytes, format, targetPath, req)
	if err != nil {
		// Nothing is written yet, and the reason is in this file, so other files
		// of the same batch can go on.
		if !errors.Is(err, ErrMutationRefused) {
			err = fmt.Errorf("%w: %w", ErrMutationRefused, err)
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, refuseSlow(ctx, err)
	}
	diffs := computeTagDiffs(prior.Tags, newTags)
	changed := len(diffs) > 0 || req.CoverArt != nil || !bytes.Equal(origBytes, updatedBytes)

	info, err := AtomicWriteFile(req.Root, targetPath, updatedBytes, expected, req.Options)
	if err != nil {
		return nil, err
	}

	var sidecarHash string
	if isCreatableSidecarFormat(format) {
		sidecarHash = fmt.Sprintf("%x", sha256.Sum256(updatedBytes))
	}
	return &TagWriteResult{
		SidecarHash:         sidecarHash,
		Created:             expected == nil,
		TargetPath:          targetPath,
		Format:              format,
		RedirectedToSidecar: redirected,
		Changed:             changed,
		Diffs:               diffs,
		Prior:               prior,
		NewSize:             info.Size(),
		NewModTime:          info.ModTime(),
	}, nil
}

// updateContent returns the new content of a file, what the write replaced and
// the tags that the new content reads as.
func updateContent(origBytes []byte, format, targetPath string, req TagWriteRequest) (updatedBytes []byte, prior *PriorTagSnapshot, newTags map[string][]string, err error) {
	prior = &PriorTagSnapshot{
		Format:     format,
		Path:       targetPath,
		Tags:       map[string][]string{},
		CapturedAt: time.Now().UTC(),
	}

	if isCreatableSidecarFormat(format) && len(origBytes) > maxSidecar {
		return nil, nil, nil, fmt.Errorf("%w: sidecar exceeds %d bytes", ErrMutationRefused, maxSidecar)
	}
	writes := !onlyUndoes(req.Tags, req.Options)
	if writes && len(origBytes) > 0 {
		if err := checkContent(origBytes, format, req.Tags); err != nil {
			return nil, nil, nil, err
		}
	}
	rawBefore, err := readEmbeddedTags(origBytes, format)
	if err != nil {
		return nil, nil, nil, err
	}
	if writes && rawBefore != nil {
		if err := checkValues(embeddedValues(rawBefore, format), normalizeKeys(req.Tags, format)); err != nil {
			return nil, nil, nil, err
		}
	}
	switch format {
	case "mp3", "wav", "aiff", "aif":
		oldTags, oldCover, err := readID3Fields(origBytes, "."+format)
		if err != nil {
			return nil, nil, nil, err
		}
		prior.Tags = oldTags
		prior.HasCoverArt = oldCover != nil
		updatedBytes, err = WriteID3(origBytes, "."+format, req.Tags, req.CoverArt, req.Options)
		if err != nil {
			return nil, nil, nil, err
		}
		newTags, _, err = readID3Fields(updatedBytes, "."+format)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("tagwrite: post-write verify id3: %w", err)
		}

	case "flac":
		oldTags, oldCover, err := ReadFLAC(origBytes)
		if err != nil {
			return nil, nil, nil, err
		}
		prior.Tags = oldTags
		prior.HasCoverArt = oldCover != nil
		updatedBytes, err = WriteFLAC(origBytes, req.Tags, req.CoverArt, req.Options)
		if err != nil {
			return nil, nil, nil, err
		}
		newTags, _, err = ReadFLAC(updatedBytes)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("tagwrite: post-write verify flac: %w", err)
		}

	case "mp4", "m4a", "m4b", "m4v", "mov":
		oldTags, oldCover, err := ReadMP4(origBytes)
		if err != nil {
			return nil, nil, nil, err
		}
		prior.Tags = oldTags
		prior.HasCoverArt = oldCover != nil
		updatedBytes, err = WriteMP4(origBytes, req.Tags, req.CoverArt, req.Options)
		if err != nil {
			return nil, nil, nil, err
		}
		newTags, _, err = ReadMP4(updatedBytes)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("tagwrite: post-write verify mp4: %w", err)
		}

	case "jpg", "jpeg", "png", "webp":
		oldXMP, err := photometa.ExtractXMPBytes(origBytes)
		if err != nil {
			return nil, nil, nil, err
		}
		if len(oldXMP) > 0 {
			prior.Tags, err = ParseXMPPacket(oldXMP)
			if err != nil {
				return nil, nil, nil, err
			}
		}
		part, err := photometa.XMPPart(origBytes)
		if err != nil {
			return nil, nil, nil, err
		}
		prior.Raw = []RawTag{{Key: rawXMPPartKey, Data: part}}
		var newXMP []byte
		if restore := req.Options.Restore; holdsTag(restore, rawXMPPartKey) {
			updatedBytes, err = photometa.ReplaceXMPPart(origBytes, restore[0].Data)
		} else if newXMP, err = BuildXMPPacket(oldXMP, req.Tags, req.Options); err == nil {
			updatedBytes, err = photometa.EmbedXMPBytes(origBytes, newXMP)
		}
		if errors.Is(err, photometa.ErrXMPRefused) {
			err = fmt.Errorf("%w: %w", ErrMutationRefused, err)
		}
		if err != nil {
			return nil, nil, nil, err
		}
		verifiedXMP, err := photometa.ExtractXMPBytes(updatedBytes)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("tagwrite: post-write verify image xmp: %w", err)
		}
		newTags, err = ParseXMPPacket(verifiedXMP)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("tagwrite: post-write parse image xmp: %w", err)
		}

	case "nfo":
		prior.RawSidecar = append([]byte(nil), origBytes...)
		if len(bytes.TrimSpace(origBytes)) > 0 {
			blocks, err := ReadNFO(origBytes)
			if err != nil {
				return nil, nil, nil, err
			}
			prior.Tags = NFOTags(blocks)
		}
		updatedBytes, err = WriteNFO(origBytes, req.NFORoot, req.Tags, req.Options)
		if err != nil {
			return nil, nil, nil, err
		}
		blocks, err := ReadNFO(updatedBytes)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("tagwrite: post-write verify nfo: %w", err)
		}
		newTags = NFOTags(blocks)

	case "lrc":
		prior.RawSidecar = append([]byte(nil), origBytes...)
		prior.Tags = ReadLRC(origBytes)
		updatedBytes, err = WriteLRC(origBytes, req.Tags, req.Options)
		if err != nil {
			return nil, nil, nil, err
		}
		newTags = ReadLRC(updatedBytes)

	case "json", "abs-json":
		prior.RawSidecar = append([]byte(nil), origBytes...)
		prior.Tags, err = ReadJSONSidecar(origBytes)
		if err != nil {
			return nil, nil, nil, err
		}
		isABS := format == "abs-json" || strings.EqualFold(path.Base(targetPath), "metadata.json")
		updatedBytes, err = WriteJSONSidecar(origBytes, req.Tags, isABS, req.Options)
		if err != nil {
			return nil, nil, nil, err
		}
		newTags, err = ReadJSONSidecar(updatedBytes)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("tagwrite: post-write verify json: %w", err)
		}

	case "opf":
		prior.RawSidecar = append([]byte(nil), origBytes...)
		prior.Tags, err = ReadOPF(origBytes)
		if err != nil {
			return nil, nil, nil, err
		}
		updatedBytes, err = WriteOPF(origBytes, req.Tags, req.Options)
		if err != nil {
			return nil, nil, nil, err
		}
		newTags, err = ReadOPF(updatedBytes)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("tagwrite: post-write verify opf: %w", err)
		}

	case "xmp":
		prior.RawSidecar = append([]byte(nil), origBytes...)
		prior.Tags, err = ParseXMPPacket(origBytes)
		if err != nil {
			return nil, nil, nil, err
		}
		updatedBytes, err = BuildXMPPacket(origBytes, req.Tags, req.Options)
		if err != nil {
			return nil, nil, nil, err
		}
		newTags, err = ParseXMPPacket(updatedBytes)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("tagwrite: post-write verify xmp: %w", err)
		}

	default:
		return nil, nil, nil, fmt.Errorf("%w: unsupported format %q", ErrMutationRefused, format)
	}

	if prior.Raw == nil {
		rawAfter, err := readEmbeddedTags(updatedBytes, format)
		if err != nil {
			return nil, nil, nil, err
		}
		prior.Raw = replacedTags(rawBefore, rawAfter)
	}
	switch format {
	case "nfo", "json", "abs-json", "opf":
		if !writes {
			break
		}
		if err := checkValues(foldedValues(prior.Tags), normalizeKeys(req.Tags, format)); err != nil {
			return nil, nil, nil, err
		}
	}
	prior.Tags = decodeLegacyTags(prior.Tags)
	return updatedBytes, prior, decodeLegacyTags(newTags), nil
}

// refuseInvalid marks a file that cannot be read as refused, so that other files
// of the same batch can go on.
func refuseInvalid(err error) error {
	if errors.Is(err, ErrInvalidContainer) && !errors.Is(err, ErrMutationRefused) {
		return fmt.Errorf("%w: %w", ErrMutationRefused, err)
	}
	return err
}

func isCreatableSidecarFormat(format string) bool {
	switch format {
	case "nfo", "lrc", "json", "abs-json", "opf", "xmp":
		return true
	default:
		return false
	}
}
