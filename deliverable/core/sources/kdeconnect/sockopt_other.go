//go:build !unix

package kdeconnect

import "syscall"

func reuseAddr(network, address string, c syscall.RawConn) error { return nil }
