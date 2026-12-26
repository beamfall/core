// Package privatetoken protects relay carrier and stream token credentials.
package privatetoken

import "errors"

var ErrPrivateToken = errors.New("token requires a private regular file with protected full control for the process user and Local System")

// Write creates a new private token without replacing any existing file.
func Write(path string, data []byte) error {
	f, err := createToken(path)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}
