package localsend

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// stockPeer is a fake stock LocalSend receiver (localsend.md "Acknowledgement"): it answers as
// the official app does and never sets the mux acknowledgement header.
type stockPeer struct {
	srv     *httptest.Server
	release chan int // the status the held prepare-upload answers with
	held    atomic.Bool
}

func newStockPeer(t *testing.T, answer func(sp *stockPeer, w http.ResponseWriter, r *http.Request, req prepareUploadRequest)) *stockPeer {
	t.Helper()
	sp := &stockPeer{release: make(chan int, 1)}
	mux := http.NewServeMux()
	mux.HandleFunc(apiPrefix+"prepare-upload", func(w http.ResponseWriter, r *http.Request) {
		var req prepareUploadRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		answer(sp, w, r, req)
	})
	mux.HandleFunc(apiPrefix+"upload", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc(apiPrefix+"cancel", func(http.ResponseWriter, *http.Request) {})
	sp.srv = httptest.NewServer(mux)
	t.Cleanup(sp.srv.Close)
	return sp
}

func (sp *stockPeer) device(t *testing.T) Device {
	host, port, _ := net.SplitHostPort(sp.srv.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	return Device{Alias: "Stock", IP: host, Port: p, Protocol: "http"}
}

// holdThenAnswer keeps the request open, as LocalSend does while its page waits for a tap.
func holdThenAnswer(sp *stockPeer, w http.ResponseWriter, _ *http.Request, req prepareUploadRequest) {
	sp.held.Store(true)
	code := <-sp.release
	if code != http.StatusOK {
		w.WriteHeader(code)
		return
	}
	resp := prepareUploadResponse{SessionID: "s1", Files: map[string]string{}}
	for id := range req.Files {
		resp.Files[id] = "tok-" + id
	}
	writeJSON(w, resp)
}

func quickPeer(t *testing.T, mod func(*Options)) *testPeer {
	return startPeer(t, 0, "Alice", NewMemoryBus(), func(o *Options) {
		o.OfferHeld = 50 * time.Millisecond
		if mod != nil {
			mod(o)
		}
	})
}

func TestStockTextIsSentWhileHeldAndSeenOnTap(t *testing.T) {
	a := quickPeer(t, nil)
	sp := newStockPeer(t, holdThenAnswer)
	offered := make(chan struct{}, 1)
	text := "On my way"
	done := make(chan *SendResult, 1)
	go func() {
		res, err := a.SendWith(context.Background(), sp.device(t), []OutFile{{ID: "text", Name: "message.txt", Text: &text}}, "",
			SendHooks{Offered: func() { offered <- struct{}{} }})
		if err != nil {
			t.Error(err)
		}
		done <- res
	}()
	select {
	case <-offered:
	case <-time.After(5 * time.Second):
		t.Fatal("a held text offer was not reported as shown")
	}
	// The person taps Close: LocalSend answers a message with 204.
	sp.release <- http.StatusNoContent
	res := <-done
	if res == nil || !res.Seen || len(res.Accepted) != 1 {
		t.Fatalf("a tapped message: %+v", res)
	}
}

func TestStockRefusalIsNotShown(t *testing.T) {
	a := quickPeer(t, func(o *Options) { o.OfferHeld = 300 * time.Millisecond })
	for _, code := range []int{http.StatusUnauthorized, http.StatusConflict} {
		sp := newStockPeer(t, func(_ *stockPeer, w http.ResponseWriter, _ *http.Request, _ prepareUploadRequest) {
			w.WriteHeader(code)
		})
		var offered atomic.Bool
		text := "Hi"
		_, err := a.SendWith(context.Background(), sp.device(t), []OutFile{{ID: "text", Name: "message.txt", Text: &text}}, "",
			SendHooks{Offered: func() { offered.Store(true) }})
		if err == nil {
			t.Fatalf("HTTP %d was taken as success", code)
		}
		time.Sleep(400 * time.Millisecond)
		if offered.Load() {
			t.Fatalf("HTTP %d at once still counted the text as shown", code)
		}
	}
}

func TestStockFilesAreDeliveredNotSeen(t *testing.T) {
	a := quickPeer(t, nil)
	sp := newStockPeer(t, holdThenAnswer)
	sp.release <- http.StatusOK // Quick Save: accepted without a person
	var uploaded []string
	res, err := a.SendWith(context.Background(), sp.device(t), []OutFile{{ID: "1", Name: "a.txt", Path: writeFile(t, "a.txt", "x")}}, "",
		SendHooks{Uploaded: func(id string) { uploaded = append(uploaded, id) }})
	if err != nil || len(uploaded) != 1 || res.Seen {
		t.Fatalf("stock files: res %+v uploaded %v err %v", res, uploaded, err)
	}
}

func TestStockDeclinedMessage(t *testing.T) {
	a := quickPeer(t, nil)
	sp := newStockPeer(t, holdThenAnswer)
	sp.release <- http.StatusForbidden
	text := "Hi"
	if _, err := a.SendWith(context.Background(), sp.device(t), []OutFile{{ID: "text", Name: "message.txt", Text: &text}}, "", SendHooks{}); !errors.Is(err, ErrDeclined) {
		t.Fatalf("declined: %v", err)
	}
}

func TestMuxReceiverAcknowledgesFiles(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice", bus, nil)
	b := startPeer(t, 1, "Bob", bus, nil)
	b.rec.decide = accept(true)
	res, err := a.Send(context.Background(), b.self(), []OutFile{{ID: "1", Name: "a.txt", Path: writeFile(t, "a.txt", "x")}}, "", nil)
	if err != nil || !res.Seen || len(res.Accepted) != 1 {
		t.Fatalf("mux receiver: res %+v err %v", res, err)
	}
}
