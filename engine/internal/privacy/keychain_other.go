//go:build !darwin || !cgo

package privacy

import "errors"

type Keychain struct{}

func (Keychain) Get(string) ([]byte, error) {
	return nil, errors.New("system Keychain requires macOS and CGO; sensitive mode disabled")
}
func (Keychain) Set(string, []byte) error {
	return errors.New("system Keychain requires macOS and CGO; sensitive mode disabled")
}

func (Keychain) Delete(string) error { return errors.New("system Keychain requires macOS and CGO") }
