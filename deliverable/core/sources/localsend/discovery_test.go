package localsend

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func TestManagedDiscoveryScansAndLosesLink(t *testing.T) {
	var registrations atomic.Int32
	stock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/localsend/v2/register" || r.Method != http.MethodPost {
			t.Errorf("unexpected discovery route %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		registrations.Add(1)
		_ = json.NewEncoder(w).Encode(Info{Alias: "Fictional desktop", Fingerprint: "fixture-stock-fingerprint", Protocol: "http"})
	}))
	defer stock.Close()
	bus := NewMemoryBus()
	peer := startPeer(t, 0, "Fictional phone", bus, func(o *Options) {
		o.ManagedLink = true
		o.ScanHosts = func() []string { return []string{"127.0.0.1"} }
		o.ScanPort = stock.Listener.Addr().(*net.TCPAddr).Port
		o.FallbackDelay = 40 * time.Millisecond
	})

	peer.Resume()
	if got := peer.DiscoveryStatus(); got.Scanning || got.Nearby != 0 {
		t.Fatalf("no Wi-Fi link: %+v", got)
	}
	link := DiscoveryLink{Interface: "fixture", Index: 1, Network: 7, IPv4: netip.MustParsePrefix("127.0.0.1/24")}
	peer.SetDiscoveryLink(link)
	if got := peer.DiscoveryStatus(); !got.Scanning || got.AnnounceSentSeconds == nil || got.Interface != "fixture" {
		t.Fatalf("link should trigger discovery: %+v", got)
	}
	waitUntil(t, "plain HTTP stock fallback", func() bool {
		status := peer.DiscoveryStatus()
		return !status.Scanning && status.Nearby == 1
	})
	got := peer.Devices()[0]
	if got.Authenticated || got.Protocol != "http" || got.Fingerprint != "fixture-stock-fingerprint" {
		t.Fatalf("HTTP result was not an unverified stock peer: %+v", got)
	}

	// The manual scan still runs even if a known device is already visible.
	peer.Refresh()
	waitUntil(t, "repeat scan", func() bool { return registrations.Load() == 2 && !peer.DiscoveryStatus().Scanning })
	port := peer.Port()
	peer.SetDiscoveryLink(DiscoveryLink{})
	if got := peer.DiscoveryStatus(); got.Scanning || got.Nearby != 0 || got.AnnounceSentSeconds != nil || got.Interface != "" {
		t.Fatalf("off Wi-Fi: %+v", got)
	}
	if peer.Port() != port {
		t.Fatal("Wi-Fi loss restarted the transfer server")
	}
	peer.SetDiscoveryLink(DiscoveryLink{Interface: "fixture-next", Index: 2, Network: 8, IPv4: link.IPv4})
	waitUntil(t, "scan following reconnection", func() bool { return registrations.Load() == 3 && peer.DiscoveryStatus().Nearby == 1 })
	if peer.Port() != port {
		t.Fatal("Wi-Fi reconnection restarted the transfer server")
	}
}

func TestDiscoverySubnetHosts(t *testing.T) {
	for _, tt := range []struct {
		prefix string
		count  int
		first  string
		last   string
	}{
		{"192.0.2.42/16", 253, "192.0.2.1", "192.0.2.254"},
		{"192.0.2.42/29", 5, "192.0.2.41", "192.0.2.46"},
		{"192.0.2.42/32", 0, "", ""},
		{"2001:db8::1/64", 0, "", ""},
	} {
		t.Run(tt.prefix, func(t *testing.T) {
			prefix := netip.MustParsePrefix(tt.prefix)
			hosts := subnetHosts(prefix)
			if len(hosts) != tt.count || len(hosts) > 0 && (hosts[0] != tt.first || hosts[len(hosts)-1] != tt.last) {
				t.Fatalf("unexpected hosts: %v", hosts)
			}
			for _, host := range hosts {
				if host == prefix.Addr().String() {
					t.Fatal("included own address")
				}
			}
		})
	}
}

func TestManagedDiscoveryReannouncesOnResume(t *testing.T) {
	bus := NewMemoryBus()
	peer := startPeer(t, 0, "Fictional phone", bus, func(o *Options) {
		o.ManagedLink = true
		o.ScanHosts = func() []string { return nil }
		o.FallbackDelay = 10 * time.Millisecond
		o.DeviceTTL = 80 * time.Millisecond
	})
	link := DiscoveryLink{Interface: "fixture", Index: 1, Network: 7, IPv4: netip.MustParsePrefix("127.0.0.1/24")}
	peer.SetDiscoveryLink(link)
	waitUntil(t, "initial discovery to settle", func() bool { return !peer.DiscoveryStatus().Scanning })
	observer := bus.Join("127.0.0.1")
	defer observer.Close()
	announce := false
	data, _ := json.Marshal(Info{Fingerprint: "fixture-peer", Alias: "Fictional peer", Announce: &announce})
	if err := observer.Send(data); err != nil {
		t.Fatal(err)
	}
	<-observer.Packets() // observing one's own injected announcement
	waitUntil(t, "received announce age and nearby peer", func() bool {
		got := peer.DiscoveryStatus()
		return got.AnnounceReceivedSeconds != nil && got.Nearby == 1
	})
	waitUntil(t, "cached peer expiry", func() bool { return peer.DiscoveryStatus().Nearby == 0 })
	peer.Resume()
	select {
	case pkt := <-observer.Packets():
		var got Info
		if err := json.Unmarshal(pkt.Data, &got); err != nil || !got.wantsAnswer() || got.Fingerprint != peer.Fingerprint() {
			t.Fatalf("resume emitted an invalid announcement: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("resume did not announce")
	}
}
