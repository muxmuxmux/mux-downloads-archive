//go:build unix && !darwin

package kdeconnect

import "syscall"

// reuseAddr lets most share UDP 1716 with the official KDE Connect app, which binds it with
// SO_REUSEADDR too (kdeconnect.md "A device of its own").
func reuseAddr(network, address string, c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
	})
	if err != nil {
		return err
	}
	return serr
}
