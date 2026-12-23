package tagwrite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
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
	runner := ffmpeg.New()
	if shim := ffmpeg.DefaultShimPath(); shim != "" {
		runner.SetHardeningShim(shim)
	}
	if err := runner.RemuxMetadata(ctx, srcPath, dstPath, args); err != nil {
		return fmt.Errorf("tagwrite: ffmpeg mkv remux failed: %w", err)
	}
	return nil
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
	canonRoot, err := filepath.EvalSymlinks(root.Name())
	if err != nil {
		return nil, fmt.Errorf("tagwrite: canonicalize root: %w", err)
	}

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

	absSrc := filepath.Join(canonRoot, filepath.FromSlash(clean))

	// Flatten requested metadata updates.
	flat := make(map[string]string, len(updates))
	probeKeys := make([]string, 0, len(updates))
	for k, vals := range updates {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" {
			continue
		}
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
			return nil, fmt.Errorf("tagwrite: probe mkv metadata: %w", pErr)
		}
		for k, v := range probed {
			if v != "" {
				priorTags[k] = []string{v}
			}
		}
	}

	// Create sibling temp file inside root with O_CREATE|O_EXCL, 0600, preserving extension so ffmpeg selects the right muxer.
	dir := path.Dir(clean)
	base := path.Base(clean)
	ext := path.Ext(base)
	tmpBase, err := randomTempName(strings.TrimSuffix(base, ext))
	if err != nil {
		return nil, err
	}
	tmpName := tmpBase + ext
	tmpRel := tmpName
	if dir != "." && dir != "" {
		tmpRel = path.Join(dir, tmpName)
	}
	f, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("tagwrite: create mkv temp: %w", err)
	}
	_ = f.Close()

	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpRel)
		}
	}()

	absTmp := filepath.Join(canonRoot, filepath.FromSlash(tmpRel))
	if err := remuxFn(ctx, absSrc, absTmp, flat); err != nil {
		return nil, err
	}

	// Sync temp file before swap.
	tf, err := root.OpenFile(tmpRel, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	syncErr := tf.Sync()
	closeErr := tf.Close()
	if syncErr != nil {
		return nil, fmt.Errorf("tagwrite: fsync mkv temp: %w", syncErr)
	}
	if closeErr != nil {
		return nil, closeErr
	}

	if id.Mode != 0 {
		if err := root.Chmod(tmpRel, id.Mode.Perm()); err != nil {
			return nil, fmt.Errorf("tagwrite: preserve mode: %w", err)
		}
	}
	if opts.PreserveTimestamps && !id.ModTime.IsZero() {
		if err := root.Chtimes(tmpRel, id.ModTime, id.ModTime); err != nil {
			return nil, fmt.Errorf("tagwrite: preserve timestamps: %w", err)
		}
	}

	cur, err := StatIdentity(root, clean)
	if err != nil {
		return nil, fmt.Errorf("%w: re-stat failed: %v", ErrConcurrentModification, err)
	}
	if !fileIdentityMatches(id, cur) {
		return nil, ErrConcurrentModification
	}

	if err := root.Rename(tmpRel, clean); err != nil {
		return nil, fmt.Errorf("tagwrite: atomic rename mkv: %w", err)
	}
	cleanup = false

	if err := syncDir(root, dir); err != nil {
		return nil, fmt.Errorf("tagwrite: sync parent dir: %w", err)
	}
	finalInfo, err := root.Stat(clean)
	if err != nil {
		return nil, err
	}

	newTags := cloneTagMap(priorTags)
	for k, v := range flat {
		if v == "" {
			delete(newTags, k)
		} else {
			newTags[k] = []string{v}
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
