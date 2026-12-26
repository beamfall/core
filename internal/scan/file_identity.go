package scan

import "io/fs"

// SameRevision permits reuse of an indexed file only when the operating
// system also confirms its change time. Modification time can be restored.
func SameRevision(a, b fs.FileInfo) bool {
	id := fileIdentityOf(a)
	return id.Known() && id.CtimeNS != 0 && id == fileIdentityOf(b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
