package mcpserver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestListenerSwitchesBetweenHTTPSAndLoopbackHTTP(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	_, cred := e.addClient(readGrant)
	// Load a configuration persisted before the scheme field existed.
	legacyConfig, err := json.Marshal(map[string]any{"enabled": true, "port": port})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.db.setMeta(ctx, "config", string(legacyConfig)); err != nil {
		t.Fatal(err)
	}
	s, err := New(ctx, e.s.opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	st := s.SetActive(true)
	if st.Scheme != schemeHTTPS || !strings.HasPrefix(st.URL, "https://127.0.0.1:") || st.Fingerprint == "" {
		t.Fatalf("legacy listener: %+v", st)
	}
	pem, fingerprint, err := s.CertificatePEM()
	if err != nil || fingerprint != st.Fingerprint {
		t.Fatalf("certificate fingerprint = %q, want %q (%v)", fingerprint, st.Fingerprint, err)
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool()}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	ping := func(url, credential string) (*http.Response, error) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if err != nil {
			t.Fatal(err)
		}
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		resp, err := client.Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		return resp, err
	}
	if _, err := ping(st.URL, ""); err == nil || !errors.As(err, new(x509.UnknownAuthorityError)) {
		t.Fatalf("untrusted HTTPS: got %v, want unknown certificate authority", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(pem)) {
		t.Fatal("exported certificate PEM is invalid")
	}
	trusted := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	t.Cleanup(trusted.CloseIdleConnections)
	client.Transport = trusted
	if resp, err := ping(st.URL, cred); err != nil || resp.StatusCode != http.StatusOK || resp.TLS == nil {
		t.Fatalf("trusted HTTPS: response %v, error %v", resp, err)
	}
	httpsURL := st.URL
	cfg := st.Config
	cfg.Scheme = schemeHTTP
	st, err = s.Apply(ctx, cfg)
	if err != nil || st.URL != "http"+strings.TrimPrefix(httpsURL, "https") ||
		st.Fingerprint != "" || st.LANURL != "" || len(st.Listening) != 1 {
		t.Fatalf("HTTP listener: %+v (%v)", st, err)
	}
	if _, _, err := s.CertificatePEM(); err == nil {
		t.Fatal("HTTP offered a certificate")
	}
	if resp, err := ping(st.URL, cred); err != nil || resp.StatusCode != http.StatusOK || resp.TLS != nil {
		t.Fatalf("authenticated HTTP: response %v, error %v", resp, err)
	}
	issuer := strings.TrimSuffix(st.URL, "/mcp")
	challenge := `Bearer resource_metadata="` + issuer + `/.well-known/oauth-protected-resource"`
	if resp, err := ping(st.URL, ""); err != nil || resp.StatusCode != http.StatusUnauthorized ||
		resp.Header.Get("WWW-Authenticate") != challenge {
		t.Fatalf("unauthenticated HTTP: response %v, error %v", resp, err)
	}
	for path, field := range map[string]string{
		"/.well-known/oauth-protected-resource/mcp": "resource",
		"/.well-known/oauth-authorization-server":   "issuer",
	} {
		resp, err := client.Get(issuer + path)
		if err != nil {
			t.Fatal(err)
		}
		var metadata map[string]any
		err = json.NewDecoder(resp.Body).Decode(&metadata)
		resp.Body.Close()
		want := issuer
		if field == "resource" {
			want = st.URL
		}
		if err != nil || resp.StatusCode != http.StatusOK || metadata[field] != want {
			t.Fatalf("HTTP discovery %s = %v (%d, %v), want %q", path, metadata, resp.StatusCode, err, want)
		}
	}
	invalid := cfg
	invalid.LAN, invalid.LANAddress = true, "192.168.5.2"
	if _, err := s.Apply(ctx, invalid); err == nil || s.Config() != cfg {
		t.Fatalf("HTTP with LAN: config %+v, error %v", s.Config(), err)
	}
	invalid = cfg
	invalid.Scheme = "ftp"
	if _, err := s.Apply(ctx, invalid); err == nil || s.Config() != cfg {
		t.Fatalf("unknown protocol: config %+v, error %v", s.Config(), err)
	}
	reloaded, err := New(ctx, e.s.opts)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Config() != cfg {
		t.Fatalf("reloaded HTTP config %+v, want %+v", reloaded.Config(), cfg)
	}
	cfg.Scheme = schemeHTTPS
	st, err = s.Apply(ctx, cfg)
	if err != nil || st.URL != httpsURL || st.Fingerprint != fingerprint {
		t.Fatalf("restored TLS identity: %+v (%v)", st, err)
	}
	if resp, err := ping(st.URL, cred); err != nil || resp.StatusCode != http.StatusOK || resp.TLS == nil {
		t.Fatalf("restored HTTPS: response %v, error %v", resp, err)
	}
}
