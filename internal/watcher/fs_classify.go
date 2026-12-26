package watcher

const (
	fsMagicNFS  int64 = 0x6969
	fsMagicCIFS int64 = 0xff534d42
	fsMagicSMB2 int64 = 0xfe534d42
	fsMagicFUSE int64 = 0x65735546
)

func classifyLinuxFSType(fsType int64) (string, bool) {
	switch fsType {
	case fsMagicNFS:
		return "nfs", true
	case fsMagicCIFS, fsMagicSMB2:
		return "smb", true
	case fsMagicFUSE:
		return "fuse", true
	default:
		return "", false
	}
}

func classifyDarwinFSType(name string) (string, bool) {
	switch name {
	case "nfs":
		return "nfs", true
	case "smbfs":
		return "smb", true
	case "afpfs", "webdav":
		return name, true
	case "macfuse", "osxfuse", "fusefs", "fuse-t":
		return "fuse", true
	default:
		return "", false
	}
}
