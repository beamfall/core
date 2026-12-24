//go:build !linux && !darwin

package tagwrite

import "os"

func isAccessRule(string) bool { return false }

func readFileAttrs(*os.File) (map[string][]byte, error) { return nil, nil }

func setFileAttr(*os.File, string, []byte) error { return nil }
