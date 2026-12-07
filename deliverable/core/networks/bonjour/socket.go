//go:build linux || darwin

package bonjour

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"

	"golang.org/x/net/ipv4"
	"golang.org/x/sys/unix"
)

// udpConn is the real mDNS socket: UDP on port 5353 shared with the system's own responder
// (SO_REUSEADDR and SO_REUSEPORT), joined to 224.0.0.251 on one interface. The interface is
// given by index, so nothing here asks the kernel to list interfaces, which Android 11 and later
// refuse to apps.
type udpConn struct {
	pc        net.PacketConn
	p         *ipv4.PacketConn
	group     *net.UDPAddr
	advertise bool
}

func reuse(network, address string, c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		if serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); serr != nil {
			return
		}
		serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
	})
	if err != nil {
		return err
	}
	return serr
}

// OpenMulticast opens the mDNS socket on the interface. When port 5353 can't be had, it falls back
// to another port, which can browse but not advertise.
func OpenMulticast(ifi *net.Interface) (PacketConn, error) {
	lc := net.ListenConfig{Control: reuse}
	advertise := true
	pc, err := lc.ListenPacket(context.Background(), "udp4", fmt.Sprintf("0.0.0.0:%d", mdnsPort))
	if err != nil {
		advertise = false
		if pc, err = net.ListenPacket("udp4", "0.0.0.0:0"); err != nil {
			return nil, err
		}
	}
	p := ipv4.NewPacketConn(pc)
	group := &net.UDPAddr{IP: mdnsGroup, Port: mdnsPort}
	if err = p.JoinGroup(ifi, group); err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("couldn't join the mDNS group: %w", err)
	}
	if ifi != nil {
		if err = p.SetMulticastInterface(ifi); err != nil {
			_ = pc.Close()
			return nil, fmt.Errorf("couldn't pick the multicast interface: %w", err)
		}
	}
	_ = p.SetMulticastTTL(255)
	_ = p.SetMulticastLoopback(true)
	return &udpConn{pc: pc, p: p, group: group, advertise: advertise}, nil
}

func (u *udpConn) ReadFrom(b []byte) (int, *net.UDPAddr, error) {
	n, src, err := u.pc.ReadFrom(b)
	if err != nil {
		return 0, nil, err
	}
	addr, _ := src.(*net.UDPAddr)
	return n, addr, nil
}

func (u *udpConn) WriteMulticast(b []byte) error {
	_, err := u.pc.WriteTo(b, u.group)
	return err
}

func (u *udpConn) WriteTo(b []byte, dst *net.UDPAddr) error {
	if dst == nil {
		return errors.New("no address")
	}
	_, err := u.pc.WriteTo(b, dst)
	return err
}

func (u *udpConn) Advertises() bool { return u.advertise }

func (u *udpConn) Close() error { return u.pc.Close() }
