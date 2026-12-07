package netwatch

import (
	"os"
	"syscall"
)

// Watch reports address and interface changes from the routing socket. The read blocks in the
// network poller, so an idle Mac does no work.
func Watch(onChange func()) (*Watcher, error) {
	fd, err := syscall.Socket(syscall.AF_ROUTE, syscall.SOCK_RAW, syscall.AF_UNSPEC)
	if err != nil {
		return nil, err
	}
	if err = syscall.SetNonblock(fd, true); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "route")
	d := &debouncer{fn: onChange}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 16<<10)
		for {
			n, err := f.Read(buf)
			if err != nil {
				return
			}
			if addressChange(buf[:n]) {
				d.signal()
			}
		}
	}()
	return &Watcher{close: func() error {
		d.stop()
		err := f.Close()
		<-done
		return err
	}}, nil
}

// addressChange reports whether the routing messages include an address or interface change.
// Route additions and removals (ARP and neighbour churn) are ignored.
func addressChange(b []byte) bool {
	for len(b) >= 4 {
		size := int(b[0]) | int(b[1])<<8 // rt_msghdr.rtm_msglen, host byte order (little-endian)
		if size < 4 || size > len(b) {
			return false
		}
		switch b[3] { // rtm_type
		case syscall.RTM_NEWADDR, syscall.RTM_DELADDR, syscall.RTM_IFINFO:
			return true
		}
		b = b[size:]
	}
	return false
}
