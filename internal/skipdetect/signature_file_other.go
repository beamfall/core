//go:build !darwin && !linux

package skipdetect

import "os"

// Without a reliable change time, always decode.
func signatureIdentity(os.FileInfo) fileRevision { return fileRevision{} }
