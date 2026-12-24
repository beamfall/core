//go:build !unix

package encderiv

import "os"

// ownerUID cannot name an owner off Unix.
func ownerUID(os.FileInfo) (int, bool) { return 0, false }
