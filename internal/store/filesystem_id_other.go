//go:build !darwin && !linux

package store

import "errors"

// FilesystemID is never reached here: without device numbers (fileIdentityOf)
// no mount point is found.
func FilesystemID(string) (string, error) { return "", errors.ErrUnsupported }
