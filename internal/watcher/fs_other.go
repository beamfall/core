//go:build !linux && !darwin

package watcher

func detectRemoteOrFUSE(string) (string, bool) {
	return "", false
}
