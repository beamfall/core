package qbittorrent

import "os"

// Run every pinner test through openComponents too, the open a kernel without
// openat2 takes.
func init() {
	pinners["openComponents"] = func(root string) (*os.Root, error) {
		skipOpenat2 = true
		defer func() { skipOpenat2 = false }()
		return pinRoot(root)
	}
}
