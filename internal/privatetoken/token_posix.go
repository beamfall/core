//go:build !windows

package privatetoken

import (
	"fmt"
	"os"
	"strings"
)

func ReadForDial(path string) ([]byte, error) {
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

func ReadSaved(path string) ([]byte, error) {
	return os.ReadFile(path) // #nosec G304 G703 -- fixed name in the operator's data directory
}

func createToken(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 G703 -- fixed name in a new private directory
}

func ReadStreamKey(path string) ([]byte, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path is the stream key inside the operator-configured data dir
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("%s must be mode 0600", path)
	}
	return data, nil
}

func CreateStreamTemp(dataDir string) (*os.File, error) {
	tmp, err := os.CreateTemp(dataDir, ".stream-token.key.*")
	if err != nil {
		return nil, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return nil, err
	}
	return tmp, nil
}
