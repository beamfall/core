package tagwrite

import (
	"io/fs"
	"os"
)

// accessRules is the access control list of a file, with nil data when it has
// none beyond its mode.
type accessRules struct {
	name string
	data []byte
	// unknown is set when the list could not be read.
	unknown bool
}

func (r accessRules) exist() bool { return r.data != nil || r.unknown }

// keepFileMeta gives to the group, the attributes, the mode and the access rules
// of from, as far as the system allows. What it cannot keep it leaves out, and then
// nobody gets more rights than from gave them. The setuid and setgid bits and
// capabilities stay behind, as after any write. It calls before ahead of the access
// rules and the owner, which can stop other changes.
//
// from is nil when the original cannot be opened. info is about the original.
func keepFileMeta(from *os.File, info fs.FileInfo, to *os.File, before func()) {
	perm := info.Mode().Perm()
	rules := accessRules{unknown: true}
	if from != nil {
		rules = readAccessRules(from)
		copyFileAttrs(from, to)
	}

	uid, gid := fileOwner(info)
	keptGroup := func() bool {
		is, err := to.Stat()
		if err != nil {
			return false
		}
		_, group := fileOwner(is)
		return group == gid
	}
	if !keptGroup() {
		_ = to.Chown(-1, int(gid))
	}
	inGroup := keptGroup()

	// all is what the group and the others both had, and so what is left to them
	// when they may have changed places.
	all := perm >> 3 & perm & 7
	final := perm
	if !inGroup {
		final = perm&0o700 | all<<3 | all
	}
	switch {
	case rules.exist():
		least := all & rules.leastRights()
		setFileMode(to, perm&0o700|least<<3|least)
		before()
		if !inGroup {
			rules = rules.forOtherGroup(least)
		}
		if rules.data != nil && setAccessRules(to, rules) == nil && !rulesHoldMode {
			setFileMode(to, final)
		}
	case readAccessRules(to).exist():
		// The folder gave rules that stay. Only the mode can hold them back.
		setFileMode(to, perm&0o700)
		before()
	default:
		setFileMode(to, final)
		before()
	}

	if is, err := to.Stat(); err == nil {
		if owner, _ := fileOwner(is); owner != uid {
			_ = to.Chown(int(uid), -1)
		}
	}
}

// setFileMode changes the mode if it differs, for a change can also change the
// access rules.
func setFileMode(f *os.File, mode fs.FileMode) {
	if info, err := f.Stat(); err != nil || info.Mode().Perm() != mode {
		_ = f.Chmod(mode)
	}
}
