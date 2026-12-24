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
func WriteMKVTags(ctx context.Context, root *os.Root, relPath string, updates map[string][]string, opts WriteOptions, adapter *MKVAdapter) (result *TagWriteResult, err error) {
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
	// A remux takes long, so first see whether its result could take the place.
	if err := checkReplaceable(root, clean, id); err != nil {
		return nil, err
	}
	ctx, cancel := withFileDeadline(ctx, id.Size)
	defer cancel()
	defer func() { err = refuseSlow(ctx, err) }()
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
	input, err := os.OpenFile(absSrc, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600) // #nosec G304 -- private stage directory
	if err != nil {
		return nil, err
	}
	defer input.Close()
	if _, err := io.Copy(input, contextReader{ctx, src}); err != nil {
		return nil, err
	}

	// Flatten requested metadata updates.
	flat := make(map[string]string, len(updates))
	requested := make(map[string]string, len(updates))
	for k, vals := range updates {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" {
			continue
		}
		// FFmpeg reads and writes these Matroska tags under its generic names;
		// setting the Matroska name too would leave both values in the file.
		name := lk
		switch strings.ReplaceAll(lk, " ", "_") {
		case "part_number":
			lk = "track"
		case "lead_performer":
			return nil, fmt.Errorf("%w: FFmpeg renames the tag %q", ErrMutationRefused, k)
		}
		requested[lk] = name
		if len(vals) == 0 {
			if opts.AllowClear {
				flat[lk] = ""
			}
			continue
		}
		flat[lk] = strings.Join(vals, "; ")
	}

	// An undo looks a value up under the name the caller wrote.
	priorTags := make(map[string][]string)
	var was *mkvTree
	var held map[string]string
	if adapter.ExecRemux == nil {
		if was, err = openMKVTree(ctx, input, nil); err == nil {
			if err = was.checkTagCount(); err == nil {
				held, err = was.requestedTags(requested)
			}
		}
		if err != nil {
			return nil, refuseInvalid(err)
		}
		for key, value := range held {
			priorTags[requested[key]] = []string{value}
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
		is, err := verifyMKV(ctx, was, absTmp, requested)
		if err == nil {
			err = is.checkWritten(requested, held, flat)
		}
		if err != nil {
			return nil, refuseInvalid(err)
		}
	}

	tf, err := os.Open(absTmp) // #nosec G304 -- private stage directory
	if err != nil {
		return nil, err
	}
	defer tf.Close()
	finalInfo, err := AtomicWriteFunc(root, clean, &id, opts, func(dst *os.File) error {
		_, err := io.Copy(dst, contextReader{ctx, tf})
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
