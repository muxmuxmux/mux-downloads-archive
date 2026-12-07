package localsend

import (
	"errors"
	"net"
	"sync"

	"golang.org/x/net/ipv4"
)

// Packet is one multicast datagram and the address it came from.
type Packet struct {
	Data []byte
	From net.IP
}

// Multicast carries announcements: the UDP group on a real network, or a MemoryBus in tests.
type Multicast interface {
	Send(data []byte) error
	Packets() <-chan Packet
	Close() error
}

// udpMulticast is LocalSend's multicast group on every up IPv4 interface that supports multicast.
type udpMulticast struct {
	conn   *net.UDPConn
	pc     *ipv4.PacketConn
	group  *net.UDPAddr
	ifis   []net.Interface
	out    chan Packet
	closed chan struct{}
	once   sync.Once
	sendMu sync.Mutex
}

// ListenUDP joins the multicast group on the device's interfaces and listens on its port.
func ListenUDP(group string, port int) (Multicast, error) {
	return listenUDP(group, port, multicastInterfaces())
}

// listenUDP uses the interfaces chosen by discovery, including an Android-supplied index.
func listenUDP(group string, port int, ifis []net.Interface) (Multicast, error) {
	g := &net.UDPAddr{IP: net.ParseIP(group), Port: port}
	if g.IP == nil {
		return nil, errors.New("not a multicast address")
	}
	var first *net.Interface
	if len(ifis) > 0 {
		first = &ifis[0]
	}
	// ListenMulticastUDP sets SO_REUSEADDR, so another LocalSend app on the device can share the port.
	conn, err := net.ListenMulticastUDP("udp4", first, g)
	if err != nil {
		return nil, err
	}
	pc := ipv4.NewPacketConn(conn)
	for i := 1; i < len(ifis); i++ {
		_ = pc.JoinGroup(&ifis[i], &net.UDPAddr{IP: g.IP})
	}
	_ = pc.SetMulticastLoopback(true)
	m := &udpMulticast{conn: conn, pc: pc, group: g, ifis: ifis, out: make(chan Packet, 64), closed: make(chan struct{})}
	go m.read()
	return m, nil
}

func multicastInterfaces() []net.Interface {
	all, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.Interface
	for _, ifi := range all {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		if hasIPv4(ifi) {
			out = append(out, ifi)
		}
	}
	return out
}

func hasIPv4(ifi net.Interface) bool {
	addrs, err := ifi.Addrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			return true
		}
	}
	return false
}

func (m *udpMulticast) read() {
	buf := make([]byte, 65536)
	for {
		n, from, err := m.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-m.closed:
				close(m.out)
				return
			default:
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			close(m.out)
			return
		}
		data := append([]byte(nil), buf[:n]...)
		select {
		case m.out <- Packet{Data: data, From: from.IP}:
		default: // a slow reader drops announcements rather than blocking the socket
		}
	}
}

func (m *udpMulticast) Send(data []byte) error {
	m.sendMu.Lock()
	defer m.sendMu.Unlock()
	if len(m.ifis) == 0 {
		_, err := m.conn.WriteToUDP(data, m.group)
		return err
	}
	var firstErr error
	sent := false
	for i := range m.ifis {
		if err := m.pc.SetMulticastInterface(&m.ifis[i]); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if _, err := m.pc.WriteTo(data, nil, m.group); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		sent = true
	}
	if sent {
		return nil
	}
	return firstErr
}

func (m *udpMulticast) Packets() <-chan Packet { return m.out }

func (m *udpMulticast) Close() error {
	m.once.Do(func() { close(m.closed) })
	return m.conn.Close()
}

// MemoryBus is an in-process multicast group for tests: every member hears what any member sends,
// itself included, as a real group with loopback does.
type MemoryBus struct {
	mu      sync.Mutex
	members map[*memberConn]bool
}

// NewMemoryBus returns an empty group.
func NewMemoryBus() *MemoryBus { return &MemoryBus{members: map[*memberConn]bool{}} }

// Join adds a member whose datagrams come from ip.
func (b *MemoryBus) Join(ip string) Multicast {
	m := &memberConn{bus: b, ip: net.ParseIP(ip), out: make(chan Packet, 64)}
	b.mu.Lock()
	b.members[m] = true
	b.mu.Unlock()
	return m
}

type memberConn struct {
	bus    *MemoryBus
	ip     net.IP
	out    chan Packet
	closed bool
}

func (m *memberConn) Send(data []byte) error {
	b := m.bus
	b.mu.Lock()
	defer b.mu.Unlock()
	if m.closed {
		return net.ErrClosed
	}
	for other := range b.members {
		select {
		case other.out <- Packet{Data: append([]byte(nil), data...), From: m.ip}:
		default:
		}
	}
	return nil
}

func (m *memberConn) Packets() <-chan Packet { return m.out }

func (m *memberConn) Close() error {
	b := m.bus
	b.mu.Lock()
	defer b.mu.Unlock()
	if !m.closed {
		m.closed = true
		delete(b.members, m)
		close(m.out)
	}
	return nil
}
