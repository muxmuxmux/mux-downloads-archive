//go:build !linux && !darwin

package bonjour

import (
	"errors"
	"net"
)

// OpenMulticast is not available on this platform.
func OpenMulticast(ifi *net.Interface) (PacketConn, error) {
	return nil, errors.New("bonjour: multicast is not supported on this platform")
}
