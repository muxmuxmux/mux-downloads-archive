//go:build !no_instagram

package networks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"maunium.net/go/mautrix/bridgev2"
)

type InstagramNote struct {
	ID       string
	Author   string
	Text     string
	Audience *int
	Created  int64
	Expires  int64
}

// InstagramNotes reads the inbox tray with the existing cookie transport.
// The private inbox endpoint may refuse the web session.
func InstagramNotes(ctx context.Context, login *bridgev2.UserLogin) ([]InstagramNote, error) {
	client, err := instagramStoryClient(login)
	if err != nil {
		return nil, err
	}
	const doc = "26838444193647008103482058049"
	const name = "InboxTrayRequest"
	const root = "xdt_get_inbox_tray_items"
	form := url.Values{
		"client_doc_id": {doc}, "fb_api_req_friendly_name": {name},
		"method": {"post"}, "format": {"json"}, "locale": {"user"},
		"pretty": {"false"}, "server_timestamps": {"true"},
		"enable_canonical_naming": {"true"}, "enable_canonical_variable_overrides": {"true"},
		"enable_canonical_naming_ambiguous_type_prefixing": {"true"},
		"variables": {`{"should_fetch_friend_map_user":true,"should_fetch_friend_map_entrypoint":false,"should_fetch_comment_info":false,"request":{"include_quicksnap_pog":false,"include_friend_map_pog":false,"inbox_tray_item_ids_on_client":[]},"is_saved_media_on_map_enabled":false,"is_location_likes_v2_enabled":true}`},
	}
	headers := http.Header{"X-Fb-Friendly-Name": {name}, "X-Client-Doc-Id": {doc}, "X-Root-Field-Name": {root}}
	status, body, err := instagramReadOnce(ctx, client, http.MethodPost, "https://i.instagram.com/graphql/query", form, headers, nil, nil)
	if err != nil {
		return nil, err
	}
	// A bare authorization rejection can mean only that Notes is unavailable to this client.
	errorStatus := status
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		errorStatus = http.StatusOK
	}
	if err := instagramResponseError(errorStatus, body); err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, ErrInstagramStoryResponse
	}
	return parseInstagramNotes(body)
}

func parseInstagramNotes(body []byte) ([]InstagramNote, error) {
	var envelope struct {
		Errors []json.RawMessage `json:"errors"`
		Data   struct {
			Tray struct {
				Items []struct {
					ID   json.Number `json:"inbox_tray_item_id"`
					Note *struct {
						ID               json.Number `json:"note_id"`
						Author           json.Number `json:"author_id"`
						Text             string      `json:"text"`
						Audience         *int        `json:"audience"`
						Created          int64       `json:"created_at"`
						Expires          int64       `json:"expires_at"`
						AlternateCreated int64       `json:"1lcreated_at"`
						AlternateExpires int64       `json:"1lexpires_at"`
					} `json:"note_dict"`
				} `json:"inbox_tray_items"`
			} `json:"xdt_get_inbox_tray_items"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &envelope) != nil || len(envelope.Errors) > 0 || envelope.Data.Tray.Items == nil {
		err := instagramResponseError(http.StatusOK, body)
		if err == nil {
			err = ErrInstagramStoryResponse
		}
		return nil, err
	}
	out := make([]InstagramNote, 0, len(envelope.Data.Tray.Items))
	for _, item := range envelope.Data.Tray.Items {
		note := item.Note
		if note == nil || note.Author == "" || note.Text == "" {
			continue
		}
		id := note.ID
		if id == "" {
			id = item.ID
		}
		created, expires := note.Created, note.Expires
		if created == 0 {
			created = note.AlternateCreated
		}
		if expires == 0 {
			expires = note.AlternateExpires
		}
		if id == "" || created <= 0 {
			continue
		}
		if expires == 0 {
			expires = created + 86400
		}
		out = append(out, InstagramNote{ID: string(id), Author: string(note.Author), Text: note.Text, Audience: note.Audience, Created: created, Expires: expires})
	}
	return out, nil
}
