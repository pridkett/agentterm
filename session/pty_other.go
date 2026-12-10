//go:build !unix

package session

import "errors"

// Start is not supported on this platform; use Attach with a Transport.
func Start(cfg Config) (*Session, error) {
	return nil, errors.New("session: local PTYs are not supported on this platform")
}
