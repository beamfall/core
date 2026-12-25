//go:build !unix

package scan

import "os"

const scanFileOpenFlags = os.O_RDONLY

func clearScanFileNonblock(*os.File) error { return nil }
