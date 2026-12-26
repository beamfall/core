//go:build !darwin && !linux

package store

func folderBirth(string) string { return "" }
