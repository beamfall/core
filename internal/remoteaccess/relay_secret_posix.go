//go:build !windows

package remoteaccess

import (
	"fmt"
	"os"
	"strings"
)

func readRelaySecret(path string) ([]byte, error) {
	info, err := os.Stat(path) // #nosec G703 -- path is the operator-configured secret dir/CA path, read as-is by design
	if err != nil {
		return nil, fmt.Errorf("relay token unavailable at %s (expected mode 0600)", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("relay token file %s must be mode 0600 — refusing group/other-accessible secret", path)
	}
	data, err := os.ReadFile(path) // #nosec G304 G703 -- path is the operator-configured secret dir/CA path, read as-is by design
	if err != nil {
		return nil, fmt.Errorf("relay token file %s unreadable (expected mode 0600)", path)
	}
	token := []byte(strings.TrimSpace(string(data)))
	if len(token) == 0 {
		return nil, fmt.Errorf("relay token file %s is empty (expected mode 0600)", path)
	}
	return token, nil
}
