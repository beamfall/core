package tagwrite

import (
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"os"
)

// fileMeta is what a file has besides its content and its times. A replacement
// takes all of it over.
type fileMeta struct {
	mode     fs.FileMode
	uid, gid uint32
	// attrs are the extended attributes, with the access control list as acl.
	attrs map[string][]byte
}

// maxFileAttrs bounds the bytes of extended attributes that are copied.
const maxFileAttrs = 16 << 20

const keptModeBits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky

func (m fileMeta) equal(other fileMeta) bool {
	return m.mode == other.mode && m.uid == other.uid && m.gid == other.gid && maps.EqualFunc(m.attrs, other.attrs, bytes.Equal)
}

func readFileMeta(f *os.File) (fileMeta, error) {
	info, err := f.Stat()
	if err != nil {
		return fileMeta{}, err
	}
	meta := fileMeta{mode: info.Mode() & keptModeBits}
	meta.uid, meta.gid = fileOwner(info)
	meta.attrs, err = readFileAttrs(f)
	return meta, err
}

// copyFileMeta gives to what from has and returns that. It changes only what
// differs, for some shared volumes refuse every change.
func copyFileMeta(from, to *os.File) (fileMeta, error) {
	refuse := func(what string, err error) (fileMeta, error) {
		return fileMeta{}, fmt.Errorf("%w: cannot keep the %s of the file: %w", ErrMutationRefused, what, err)
	}
	want, err := readFileMeta(from)
	if err != nil {
		return refuse("attributes", err)
	}
	have, err := readFileMeta(to)
	if err != nil {
		return refuse("attributes", err)
	}
	if want.uid != have.uid || want.gid != have.gid {
		if err := to.Chown(int(want.uid), int(want.gid)); err != nil {
			return refuse("owner", err)
		}
	}
	for name := range have.attrs {
		if _, ok := want.attrs[name]; !ok { // inherited from the folder
			if err := setFileAttr(to, name, nil); err != nil {
				return refuse("attribute "+name, err)
			}
		}
	}
	// The access rules come after the mode, for they are part of each other.
	for _, rules := range []bool{false, true} {
		if rules {
			if err := setFileMode(to, want.mode); err != nil {
				return refuse("mode", err)
			}
		}
		for name, value := range want.attrs {
			if old, ok := have.attrs[name]; isAccessRule(name) == rules && (!ok || !bytes.Equal(old, value)) {
				if err := setFileAttr(to, name, value); err != nil {
					return refuse("attribute "+name, err)
				}
			}
		}
	}
	return want, checkFileMeta(want, to)
}

func setFileMode(f *os.File, mode fs.FileMode) error {
	info, err := f.Stat()
	if err != nil || info.Mode()&keptModeBits == mode {
		return err
	}
	return f.Chmod(mode)
}

// checkFileMeta refuses a file that does not have all of want.
func checkFileMeta(want fileMeta, files ...*os.File) error {
	for _, f := range files {
		is, err := readFileMeta(f)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrMutationRefused, err)
		}
		if !is.equal(want) {
			return fmt.Errorf("%w: the owner, mode or attributes of the file would change", ErrMutationRefused)
		}
	}
	return nil
}
