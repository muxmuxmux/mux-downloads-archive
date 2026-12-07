package netwatch

import (
	"syscall"
	"testing"
)

func msg(typ byte, size int) []byte {
	b := make([]byte, size)
	b[0], b[1], b[3] = byte(size), byte(size>>8), typ
	return b
}

func TestAddressChangeFiltersRouteChurn(t *testing.T) {
	churn := append(msg(syscall.RTM_ADD, 92), msg(syscall.RTM_DELETE, 92)...)
	if addressChange(churn) {
		t.Fatal("route churn reported as a network change")
	}
	if !addressChange(append(churn, msg(syscall.RTM_NEWADDR, 20)...)) {
		t.Fatal("a new address was missed")
	}
	if !addressChange(msg(syscall.RTM_IFINFO, 112)) || !addressChange(msg(syscall.RTM_DELADDR, 20)) {
		t.Fatal("an interface or removed address was missed")
	}
	if addressChange([]byte{200, 0, 5, syscall.RTM_NEWADDR}) {
		t.Fatal("a truncated message was trusted")
	}
}

func TestWatchClosesCleanly(t *testing.T) {
	w, err := Watch(func() {})
	if err != nil {
		t.Skip("no routing socket here:", err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
}
