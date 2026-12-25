package tagwrite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

// MKVAdapter executes sandboxed ffmpeg `-map 0 -c copy -map_metadata 0` remuxing
// for Matroska (.mkv/.mka/.mks) and WebM (.webm) containers.
type MKVAdapter struct {
	// FFmpegRunner is used for probing prior metadata tags (defaults to ffmpeg.New()).
	FFmpegRunner *ffmpeg.Runner
	// ExecRemux optionally overrides ffmpeg execution in tests.
	ExecRemux func(ctx context.Context, srcPath, dstPath string, metadata map[string]string) error
}

// BuildMKVRemuxArgs constructs the exact lossless remux arguments for ffmpeg.
func BuildMKVRemuxArgs(srcPath, dstPath string, metadata map[string]string) []string {
	args := []string{
		"-y",
		"-v", "error",
		"-format_whitelist", "matroska,webm",
		"-protocol_whitelist", "file",
		"-i", srcPath,
		"-map", "0",
		"-c", "copy",
		"-map_metadata", "0",
	}
	keys := make([]string, 0, len(metadata))
	for k := range metadata {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-metadata", k+"="+metadata[k])
	}
	args = append(args, dstPath)
	return args
}

func defaultMKVRemux(ctx context.Context, srcPath, dstPath string, metadata map[string]string) error {
	args := BuildMKVRemuxArgs(srcPath, dstPath, metadata)
	src, err := os.Open(srcPath) // #nosec G304 -- private stage directory
	if err != nil {
		return err
	}
	flags, err := mkvDispositionArgs(src)
	if err := errors.Join(err, src.Close()); err != nil {
		return err
	}
	// The first frame may come after the start of the file.
	flags = append(flags, "-copyts", "-avoid_negative_ts", "disabled")
	args = slices.Insert(args, len(args)-1, flags...)
	runner := ffmpeg.New()
	if shim := ffmpeg.DefaultShimPath(); shim != "" {
		runner.SetHardeningShim(shim)
	}
	if err := runner.RemuxMetadata(ctx, srcPath, dstPath, args); err != nil {
		return fmt.Errorf("tagwrite: ffmpeg mkv remux failed: %w", err)
	}
	return nil
}

// refuseRemux marks a file that FFmpeg cannot read as refused, so that other
// files of the same batch can go on.
func refuseRemux(ctx context.Context, err error) error {
	if ctx.Err() != nil || errors.Is(err, exec.ErrNotFound) || errors.Is(err, ErrMutationRefused) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrMutationRefused, err)
}

func ensureNonSymlinkParents(root *os.Root, clean string) error {
	dir := path.Dir(clean)
	if dir == "." || dir == "" {
		return nil
	}
	parts := strings.Split(dir, "/")
	cur := ""
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur = path.Join(cur, p)
		}
		info, err := root.Lstat(cur)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: parent %q is not a real directory", ErrMutationRefused, cur)
		}
	}
	return nil
}

// WriteMKVTags updates container-level metadata tags on an MKV/WebM file inside
// root using ffmpeg `-map 0 -c copy -map_metadata 0` into a sibling temp file,
// followed by fsync, TOCTOU check, atomic rename, and syncDir.
func WriteMKVTags(ctx context.Context, root *os.Root, relPath string, updates map[string][]string, opts WriteOptions, adapter *MKVAdapter) (*TagWriteResult, error) {
	if root == nil {
		return nil, errors.New("tagwrite: nil os.Root")
	}
	clean := path.Clean(strings.ReplaceAll(relPath, "\\", "/"))
	if clean == "." || clean == "" || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") ||
		strings.HasPrefix(clean, "-") || strings.Contains(clean, ":") {
		return nil, fmt.Errorf("%w: unsafe mkv relative path %q", ErrMutationRefused, relPath)
	}
	if err := ensureNonSymlinkParents(root, clean); err != nil {
		return nil, err
	}
	id, err := StatIdentity(root, clean)
	if err != nil {
		return nil, err
	}
	// The external runner reopens paths by name. Never give it a mutable
	// library path: stage privately and publish through the pinned root.
	stage, err := os.MkdirTemp("", "beamfall-remux-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)

	if adapter == nil {
		adapter = &MKVAdapter{}
	}
	runner := adapter.FFmpegRunner
	if runner == nil {
		runner = ffmpeg.New()
	}
	remuxFn := adapter.ExecRemux
	if remuxFn == nil {
		remuxFn = defaultMKVRemux
	}

	ext := path.Ext(clean)
	absSrc := filepath.Join(stage, "input"+ext)
	src, err := root.Open(clean)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	input, err := os.OpenFile(absSrc, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- private stage directory
	if err != nil {
		return nil, err
	}
	_, copyErr := io.Copy(input, src)
	if err := errors.Join(copyErr, input.Close()); err != nil {
		return nil, err
	}

	// Flatten requested metadata updates.
	flat := make(map[string]string, len(updates))
	requested := make(map[string]string, len(updates))
	probeKeys := make([]string, 0, len(updates))
	for k, vals := range updates {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" {
			continue
		}
		// FFmpeg reads and writes this Matroska tag under its generic name;
		// setting the Matroska name too would leave both values in the file.
		name := lk
		if lk == "part_number" {
			lk = "track"
		}
		requested[lk] = name
		probeKeys = append(probeKeys, lk)
		if len(vals) == 0 {
			if opts.AllowClear {
				flat[lk] = ""
			}
			continue
		}
		flat[lk] = strings.Join(vals, "; ")
	}
	sort.Strings(probeKeys)

	priorTags := make(map[string][]string)
	if len(probeKeys) > 0 && adapter.ExecRemux == nil {
		probed, pErr := runner.ProbeMetadataTags(ctx, absSrc, probeKeys)
		if pErr != nil && !errors.Is(pErr, exec.ErrNotFound) {
			return nil, refuseRemux(ctx, fmt.Errorf("tagwrite: probe mkv metadata: %w", pErr))
		}
		for k, v := range probed {
			// An undo looks the value up under the name the caller wrote.
			if name := requested[k]; name != "" && v != "" {
				priorTags[name] = []string{v}
			}
		}
	}

	outExt := ext
	if strings.EqualFold(ext, ".mks") {
		outExt = ".mkv" // FFmpeg does not know the other name of the format.
	}
	absTmp := filepath.Join(stage, "output"+outExt)
	if err := remuxFn(ctx, absSrc, absTmp, flat); err != nil {
		return nil, refuseRemux(ctx, err)
	}
	if adapter.ExecRemux == nil {
		if err := verifyMKV(ctx, absSrc, absTmp, requested); err != nil {
			return nil, refuseInvalid(err)
		}
	}

	tf, err := os.Open(absTmp) // #nosec G304 -- private stage directory
	if err != nil {
		return nil, err
	}
	defer tf.Close()
	finalInfo, err := AtomicWriteFunc(root, clean, &id, opts, func(dst *os.File) error {
		_, err := io.Copy(dst, tf)
		return err
	})
	if err != nil {
		return nil, err
	}

	newTags := cloneTagMap(priorTags)
	for k, v := range flat {
		if v == "" {
			delete(newTags, requested[k])
		} else {
			newTags[requested[k]] = []string{v}
		}
	}
	diffs := computeTagDiffs(priorTags, newTags)

	return &TagWriteResult{
		TargetPath: clean,
		Format:     strings.TrimPrefix(strings.ToLower(ext), "."),
		Changed:    len(diffs) > 0,
		Diffs:      diffs,
		Prior: &PriorTagSnapshot{
			Format:     strings.TrimPrefix(strings.ToLower(ext), "."),
			Path:       clean,
			Tags:       priorTags,
			CapturedAt: time.Now().UTC(),
		},
		NewSize:    finalInfo.Size(),
		NewModTime: finalInfo.ModTime(),
	}, nil
}
