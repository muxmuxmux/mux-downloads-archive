package localsend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalSendStandardVerificationWire(t *testing.T) {
	ctx := context.Background()
	bus := NewMemoryBus()
	alice := startPeer(t, 0, "Alice", bus, nil)
	bob := startPeer(t, 1, "Bob", bus, func(o *Options) {
		o.RequireCertificate = func(_ context.Context, fp string) (bool, error) {
			return SameFingerprint(fp, alice.Fingerprint()), nil
		}
	})

	info, err := alice.VerificationIdentity(ctx, bob.self())
	if err != nil || info.Fingerprint != bob.Fingerprint() || info.Alias != "Bob" {
		t.Fatalf("standard HTTPS verification: %+v, %v", info, err)
	}
	insecure := bob.self()
	insecure.Protocol = "http"
	if _, err := alice.VerificationIdentity(ctx, insecure); !errors.Is(err, ErrVerificationHTTPSRequired) {
		t.Fatalf("HTTP comparison: %v", err)
	}
	wrong := bob.self()
	wrong.Fingerprint = identity(t, 2).Fingerprint()
	if _, err := alice.VerificationIdentity(ctx, wrong); !errors.Is(err, ErrFingerprint) {
		t.Fatalf("changed certificate comparison: %v", err)
	}
	wrong.Fingerprint = "claimed-non-certificate-fingerprint"
	if _, err := alice.VerificationIdentity(ctx, wrong); !errors.Is(err, ErrVerificationFingerprintFormat) {
		t.Fatalf("malformed fingerprint comparison: %v", err)
	}

	claim, err := json.Marshal(prepareUploadRequest{
		Info:  Info{Fingerprint: alice.Fingerprint()},
		Files: map[string]FileMeta{"one": {ID: "one", FileName: "one.txt", Size: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	forgedOffer := httptest.NewRecorder()
	bob.handler().ServeHTTP(forgedOffer, httptest.NewRequest(http.MethodPost, apiPrefix+"prepare-upload", bytes.NewReader(claim)))
	if forgedOffer.Code != http.StatusForbidden {
		t.Fatalf("a verified fingerprint was accepted without its certificate: HTTP %d", forgedOffer.Code)
	}

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		reply := httptest.NewRecorder()
		bob.handler().ServeHTTP(reply, httptest.NewRequest(method, "/api/mux/localsend/verification/v1", nil))
		if reply.Code != http.StatusNotFound {
			t.Errorf("retired %s request route returned HTTP %d", method, reply.Code)
		}
	}
}
