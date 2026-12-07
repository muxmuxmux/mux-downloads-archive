package kdeconnect

import (
	"io"
	"net"
	"testing"
	"time"
)

// payloadPair is a loopback TCP connection: the sender's end and the fake device's end.
func payloadPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		got <- c
	}()
	dev, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	sender := <-got
	t.Cleanup(func() { sender.Close(); dev.Close() })
	return sender, dev
}

// TestPayloadDeliveredOnlyWhenTheDeviceReadsItAll checks kdeconnect.md "What the user sees": a
// file is Delivered only when the device read the whole payload and closed the connection.
func TestPayloadDeliveredOnlyWhenTheDeviceReadsItAll(t *testing.T) {
	data := make([]byte, 1<<20)

	t.Run("read all, then closed", func(t *testing.T) {
		sender, dev := payloadPair(t)
		go func() {
			_, _ = io.CopyN(io.Discard, dev, int64(len(data)))
			dev.Close()
		}()
		if _, err := sender.Write(data); err != nil {
			t.Fatal(err)
		}
		if !peerClosedCleanly(sender, 5*time.Second) {
			t.Fatal("a device that read everything was not counted as delivered")
		}
	})

	t.Run("stopped early", func(t *testing.T) {
		sender, dev := payloadPair(t)
		go func() {
			_, _ = io.CopyN(io.Discard, dev, 1024)
			time.Sleep(200 * time.Millisecond) // the rest is in its buffer, unread
			dev.Close()
		}()
		_ = sender.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_, _ = sender.Write(data)
		if peerClosedCleanly(sender, 3*time.Second) {
			t.Fatal("a device that stopped early was counted as delivered")
		}
	})

	t.Run("never closed", func(t *testing.T) {
		sender, dev := payloadPair(t)
		go func() { _, _ = io.CopyN(io.Discard, dev, int64(len(data))) }()
		if _, err := sender.Write(data); err != nil {
			t.Fatal(err)
		}
		if peerClosedCleanly(sender, 200*time.Millisecond) {
			t.Fatal("an open connection was counted as delivered")
		}
	})
}
