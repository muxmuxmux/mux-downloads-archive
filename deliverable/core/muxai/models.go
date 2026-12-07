package muxai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// ModelInfo is one model a provider lists (mux-ai.md "Choosing a model").
type ModelInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Created int64  `json:"-"`
}

// Classify maps an HTTP status and an OpenAI-style error body to a ProviderError carrying the
// provider's own message.
func Classify(status int, body []byte) *ProviderError { return classify(status, body) }

// ParseModelList reads an OpenAI-style list ({"data":[{"id","created"}]}) or a ChatGPT-style list
// ({"models":[{"slug","display_name","visibility"}]}). ChatGPT entries without visibility "list"
// are left out. Duplicates and blank ids are dropped.
func ParseModelList(body []byte) ([]ModelInfo, error) {
	type entry struct {
		ID          string  `json:"id"`
		Slug        string  `json:"slug"`
		Name        string  `json:"name"`
		DisplayName string  `json:"display_name"`
		Visibility  *string `json:"visibility"`
		Created     int64   `json:"created"`
	}
	var list struct {
		Data   []entry `json:"data"`
		Models []entry `json:"models"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, &ProviderError{Class: ErrBadRequest, Message: "the model list was not JSON"}
	}
	var out []ModelInfo
	seen := map[string]bool{}
	for _, e := range append(list.Data, list.Models...) {
		id := strings.TrimSpace(e.ID)
		if id == "" {
			id = strings.TrimSpace(e.Slug)
		}
		if id == "" || seen[id] || (e.Visibility != nil && *e.Visibility != "list") {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(e.DisplayName)
		if name == "" {
			name = strings.TrimSpace(e.Name)
		}
		if name == "" {
			name = id
		}
		out = append(out, ModelInfo{ID: id, Name: name, Created: e.Created})
	}
	return out, nil
}

// nonChat are id fragments of OpenAI models that cannot hold a chat turn.
var nonChat = []string{"embedding", "tts", "whisper", "dall-e", "moderation", "transcribe", "audio",
	"realtime", "image", "search", "davinci", "babbage"}

// ChatModels keeps the OpenAI models that can chat, newest and most capable first: ids starting
// with "gpt-" or "o" before the rest, each group by creation time descending.
func ChatModels(ms []ModelInfo) []ModelInfo {
	out := slices.DeleteFunc(slices.Clone(ms), func(m ModelInfo) bool {
		id := strings.ToLower(m.ID)
		return slices.ContainsFunc(nonChat, func(f string) bool { return strings.Contains(id, f) })
	})
	rank := func(m ModelInfo) int {
		id := strings.ToLower(m.ID)
		if strings.HasPrefix(id, "gpt-") || strings.HasPrefix(id, "o") {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b ModelInfo) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		switch {
		case a.Created > b.Created:
			return -1
		case a.Created < b.Created:
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// IsOpenAIBase reports whether base is OpenAI's own API host.
func IsOpenAIBase(base string) bool {
	u, err := url.Parse(base)
	return err == nil && strings.EqualFold(u.Hostname(), "api.openai.com")
}

// DiscoverModels lists an OpenAI-compatible endpoint's models: GET <base>/models, and after a 404
// on a base whose path has no /v1, GET <base>/v1/models. It returns the base that answered, with
// no trailing slash. OpenAI's own host is filtered to chat models. key may be empty; it is sent
// only as the bearer credential and never appears in an error.
func DiscoverModels(ctx context.Context, client *http.Client, base, key string) ([]ModelInfo, string, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	ms, err := listModels(ctx, client, base, key)
	var pe *ProviderError
	if errors.As(err, &pe) && pe.Status == http.StatusNotFound {
		if u, perr := url.Parse(base); perr == nil && !strings.Contains(u.Path, "/v1") {
			alt := base + "/v1"
			if ms2, err2 := listModels(ctx, client, alt, key); err2 == nil {
				ms, base, err = ms2, alt, nil
			}
		}
	}
	if err != nil {
		return nil, base, err
	}
	if IsOpenAIBase(base) {
		ms = ChatModels(ms)
	}
	return ms, base, nil
}

func listModels(ctx context.Context, client *http.Client, base, key string) ([]ModelInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, &ProviderError{Class: ErrBadRequest, Message: "the base URL is not valid"}
	}
	req.Header.Set("Accept", "application/json")
	if k := strings.TrimSpace(key); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		var ne net.Error
		if ctx.Err() != nil || (errors.As(err, &ne) && ne.Timeout()) {
			return nil, &ProviderError{Class: ErrUnavailable, Message: "the provider did not answer in time"}
		}
		return nil, &ProviderError{Class: ErrUnavailable, Message: "the provider could not be reached"}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		return nil, classify(resp.StatusCode, body)
	}
	return ParseModelList(body)
}
