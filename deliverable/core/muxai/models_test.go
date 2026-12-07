package muxai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func ids(ms []ModelInfo) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return strings.Join(out, ",")
}

func TestMuxAIParseModelList(t *testing.T) {
	ms, err := ParseModelList([]byte(`{"object":"list","data":[{"id":"model-a","created":10},{"id":"model-b","created":20},{"id":"model-a"},{"id":""}]}`))
	if err != nil || ids(ms) != "model-a,model-b" || ms[1].Created != 20 || ms[0].Name != "model-a" {
		t.Fatalf("openai style = %+v %v", ms, err)
	}
	ms, err = ParseModelList([]byte(`{"models":[{"slug":"gpt-plan","display_name":"Plan model","visibility":"list"},{"slug":"gpt-hidden","visibility":"hide"},{"slug":"gpt-plain","visibility":"list"}]}`))
	if err != nil || ids(ms) != "gpt-plan,gpt-plain" || ms[0].Name != "Plan model" || ms[1].Name != "gpt-plain" {
		t.Fatalf("chatgpt style = %+v %v", ms, err)
	}
	if _, err := ParseModelList([]byte(`<html>nope</html>`)); err == nil {
		t.Fatal("non-JSON accepted")
	}
	ms, err = ParseModelList([]byte(`{"data":[]}`))
	if err != nil || len(ms) != 0 {
		t.Fatalf("empty = %+v %v", ms, err)
	}
}

func TestMuxAIChatModelsFilterAndSort(t *testing.T) {
	in := []ModelInfo{
		{ID: "text-embedding-3-small", Created: 90}, {ID: "tts-1", Created: 91}, {ID: "whisper-1", Created: 92},
		{ID: "dall-e-3", Created: 93}, {ID: "omni-moderation-latest", Created: 94}, {ID: "gpt-4o-transcribe", Created: 95},
		{ID: "gpt-4o-audio-preview", Created: 96}, {ID: "gpt-realtime", Created: 97}, {ID: "gpt-image-1", Created: 98},
		{ID: "gpt-4o-search-preview", Created: 99}, {ID: "davinci-002", Created: 100}, {ID: "babbage-002", Created: 101},
		{ID: "chatgpt-4o-latest", Created: 50},
		{ID: "gpt-4o", Created: 10}, {ID: "o3", Created: 30}, {ID: "gpt-5", Created: 40}, {ID: "o4-mini", Created: 20},
	}
	if got := ids(ChatModels(in)); got != "gpt-5,o3,o4-mini,gpt-4o,chatgpt-4o-latest" {
		t.Fatalf("chat models = %s", got)
	}
}

// modelServer serves a model list under path, 404 elsewhere, and records the requests.
type modelServer struct {
	mu    sync.Mutex
	paths []string
	auth  []string
}

func (s *modelServer) start(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		s.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMuxAIDiscoverModelsNormalizesTheBase(t *testing.T) {
	ms := &modelServer{}
	srv := ms.start(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.Error(w, `{"error":{"message":"not found"}}`, 404)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"local-model","created":1}]}`)
	})
	ctx := context.Background()

	// Without /v1: /models 404s, then /v1/models answers and the base gains /v1.
	got, base, err := DiscoverModels(ctx, srv.Client(), srv.URL+"/", "sk-test")
	if err != nil || base != srv.URL+"/v1" || ids(got) != "local-model" {
		t.Fatalf("no /v1: %+v %q %v", got, base, err)
	}
	if strings.Join(ms.paths, " ") != "/models /v1/models" || ms.auth[0] != "Bearer sk-test" {
		t.Fatalf("requests %v %v", ms.paths, ms.auth)
	}

	// With /v1 and a trailing slash: one request, the slash is dropped.
	ms.paths = nil
	got, base, err = DiscoverModels(ctx, srv.Client(), srv.URL+"/v1/", "")
	if err != nil || base != srv.URL+"/v1" || len(got) != 1 || strings.Join(ms.paths, " ") != "/v1/models" {
		t.Fatalf("with /v1: %+v %q %v %v", got, base, err, ms.paths)
	}
	if ms.auth[len(ms.auth)-1] != "" {
		t.Fatal("an empty key sent an Authorization header")
	}

	// A 404 with /v1 already in the path is not retried.
	ms.paths = nil
	_, _, err = DiscoverModels(ctx, srv.Client(), srv.URL+"/v1/other", "")
	if pe, ok := err.(*ProviderError); !ok || pe.Status != 404 || len(ms.paths) != 1 {
		t.Fatalf("404 under /v1: %v %v", err, ms.paths)
	}
}

func TestMuxAIDiscoverModelsErrors(t *testing.T) {
	ctx := context.Background()
	ms := &modelServer{}
	unauth := ms.start(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"message":"Incorrect API key provided: sk-te****test.","type":"invalid_request_error","param":null,"code":"invalid_api_key"}}`)
	})
	_, _, err := DiscoverModels(ctx, unauth.Client(), unauth.URL+"/v1", "sk-test")
	var pe *ProviderError
	if pe, _ = err.(*ProviderError); pe == nil || pe.Class != ErrAuth || pe.Code != "invalid_api_key" ||
		!strings.Contains(pe.Message, "Incorrect API key") {
		t.Fatalf("401 = %v", err)
	}

	html := ms.start(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "<html>proxy</html>") })
	if _, _, err := DiscoverModels(ctx, html.Client(), html.URL+"/v1", ""); err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Fatalf("non-JSON = %v", err)
	}

	empty := ms.start(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"object":"list","data":[]}`) })
	got, _, err := DiscoverModels(ctx, empty.Client(), empty.URL+"/v1", "")
	if err != nil || len(got) != 0 {
		t.Fatalf("empty = %+v %v", got, err)
	}

	gone := ms.start(t, func(w http.ResponseWriter, r *http.Request) {})
	gone.Close()
	if _, _, err := DiscoverModels(ctx, http.DefaultClient, gone.URL+"/v1", ""); !IsClass(err, ErrUnavailable) {
		t.Fatalf("unreachable = %v", err)
	}
}
