//go:build !linux

package watcher

func detectRemoteOrFUSE(string) (string, bool) {
	return "", false
}
