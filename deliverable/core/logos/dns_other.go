//go:build !android || !cgo

package logos

import (
	"context"
	"errors"
	"net"
)

// SystemResolver is the system's resolver: on macOS and in tests, Go's resolver over the system's
// configured DNS servers (sender-logos.md "Lookups and caching").
func SystemResolver() Resolver { return netResolver{} }

type netResolver struct{}

func (netResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, name)
}

var errNotFound = errors.New("no such record")

// IsNotFound reports a name that does not exist or has no record of the type.
func IsNotFound(err error) bool {
	var de *net.DNSError
	if errors.As(err, &de) {
		return de.IsNotFound
	}
	return errors.Is(err, errNotFound)
}

// NotFound is the error a fake resolver returns for a missing name.
func NotFound() error { return errNotFound }
