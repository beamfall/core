//go:build windows

package playback

import (
	"fmt"
	"io/fs"
	"os"
	"path"
)

// openChecked opens dir/name relative to the root and accepts only a regular
// file. Windows has no no-follow open flag or link count through os, so the
// symlink and link-count checks of the unix build are not applied here.
func (p *stagePublisher) openChecked(dir, name string) (*os.File, error) {
	if name == "" || name != path.Base(name) || name == "." || name == ".." {
		return nil, &os.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	info, err := p.root.Lstat(path.Join(dir, name))
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", errStagedOutput, name)
	}
	return p.root.Open(path.Join(dir, name))
}
