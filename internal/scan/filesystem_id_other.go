//go:build !darwin && !linux

package scan

import "errors"

// filesystemID is never reached here: without device numbers (fileIdentityOf)
// no mount point is found.
func filesystemID(string) (string, error) { return "", errors.ErrUnsupported }
