//go:build !no_messenger

package networks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	meta "go.mau.fi/mautrix-meta/pkg/connector"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"maunium.net/go/mautrix/bridgev2"
)

type MessengerStoryOwner struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"__typename"`
}

type MessengerStoryItem struct {
	ID      string `json:"id"`
	Created int64  `json:"creation_time"`
	Expires int64  `json:"expiration_time"`
	Card    struct {
		Type string `json:"story_card_type"`
		Text string `json:"text"`
	} `json:"story_card_info"`
	Seen struct {
		Viewed bool `json:"is_seen_by_viewer"`
	} `json:"story_card_seen_state"`
}

type messengerStoryEdge[T any] struct {
	Node T `json:"node"`
}

type messengerStoryConnection[T any] struct {
	Edges []messengerStoryEdge[T] `json:"edges"`
}

type MessengerStoryBucket struct {
	ID    string                                       `json:"id"`
	Owner MessengerStoryOwner                          `json:"story_bucket_owner"`
	Items messengerStoryConnection[MessengerStoryItem] `json:"unified_stories_with_notes"`
}

var (
	ErrMessengerStorySession   = errors.New("session unavailable")
	ErrMessengerStoryChallenge = errors.New("session challenged")
	ErrMessengerStoryRateLimit = errors.New("rate limited")
	ErrMessengerStoryResponse  = errors.New("response unavailable")
)

type messengerStoryTrayData struct {
	Me *struct {
		Buckets *messengerStoryConnection[MessengerStoryBucket] `json:"unified_stories_buckets"`
	} `json:"me"`
}

const messengerTrayBucketLimit = 9

func MessengerStoryTray(ctx context.Context, login *bridgev2.UserLogin) ([]MessengerStoryBucket, int, error) {
	vars := map[string]any{
		"bucketsCount": messengerTrayBucketLimit, "extendedViewerInitialBucketID": "", "includeInitialBucket": false,
		"isFbNotesIncluded": true, "pinnedIDs": []string{}, "scale": 2.0, "storiesTrayType": "TOP_OF_FEED_TRAY",
	}
	var data messengerStoryTrayData
	code, err := messengerStoryRead(ctx, login, graphql.StoryTrayQuery, vars, &data)
	if err != nil {
		return nil, code, err
	}
	buckets := make([]MessengerStoryBucket, 0, min(messengerTrayBucketLimit, len(data.Me.Buckets.Edges)))
	for _, edge := range data.Me.Buckets.Edges[:min(messengerTrayBucketLimit, len(data.Me.Buckets.Edges))] {
		buckets = append(buckets, edge.Node)
	}
	return buckets, code, nil
}

type messengerMediaItem struct {
	ID          string `json:"id"`
	Attachments []struct {
		Media struct {
			Image struct {
				URI string `json:"uri"`
			} `json:"image"`
			PlayableURL   string `json:"playable_url"`
			VideoDelivery struct {
				Result struct {
					Progressive []struct {
						URL string `json:"progressive_url"`
					} `json:"progressive_urls"`
				} `json:"videoDeliveryResponseResult"`
			} `json:"videoDeliveryResponseFragment"`
		} `json:"media"`
	} `json:"attachments"`
}

type messengerStoryMediaData struct {
	Nodes []struct {
		ID        string                                       `json:"id"`
		Stories   messengerStoryConnection[messengerMediaItem] `json:"unified_stories"`
		WithNotes messengerStoryConnection[messengerMediaItem] `json:"unified_stories_with_notes"`
	} `json:"nodes"`
}

func MessengerStoryMedia(ctx context.Context, login *bridgev2.UserLogin, bucketID, itemID string) (string, string, int, error) {
	vars := map[string]any{
		"bucketIDs": []string{bucketID}, "scale": 2, "blur": 20,
		"shouldEnableArmadilloStoryReply": true, "shouldEnableLiveInStories": true,
		"feedbackSource": 65, "useDefaultActor": false, "feedLocation": "COMET_MEDIA_VIEWER",
		"focusCommentID": nil, "shouldDeferLoad": false, "isStoriesArchive": false,
		"isFbNotesIncluded": true,
		"__relay_internal__pv__StoriesShareAsPostEnabledrelayprovider":                                                false,
		"__relay_internal__pv__StoriesCometLWRShouldSkipViewerReactionDatarelayprovider":                              true,
		"__relay_internal__pv__StoriesShouldIncludeFbNotesrelayprovider":                                              true,
		"__relay_internal__pv__StoriesProfessionalCard3DEnabledrelayprovider":                                         true,
		"__relay_internal__pv__StoriesThreeDotsMenuEntryPoint_enable_entrypoint_qerelayprovider":                      true,
		"__relay_internal__pv__StoriesShouldEnablePhotosensitiveContentWarningrelayprovider":                          false,
		"__relay_internal__pv__ShouldEnableBakedInTextStoriesrelayprovider":                                           false,
		"__relay_internal__pv__StoriesUAFStoryPrivacyRuleConsumptionrelayprovider":                                    false,
		"__relay_internal__pv__StoriesEnableLinkStickersrelayprovider":                                                false,
		"__relay_internal__pv__StoriesMultiOptionPollSticker_enable_multi_option_poll_qerelayprovider":                false,
		"__relay_internal__pv__StoriesCountdownSticker_enable_countdown_interactivity_qerelayprovider":                false,
		"__relay_internal__pv__StoriesSliderPollSticker_enable_slider_poll_qerelayprovider":                           false,
		"__relay_internal__pv__StoriesThreeDotsMenuRelay3D_enable_relay3d_qerelayprovider":                            true,
		"__relay_internal__pv__CometAudioLanguageUtils_comet_translations_revamp_preferred_languages_gkrelayprovider": false,
		"__relay_internal__pv__StoriesViewerSheetIncludeInstagramViewersrelayprovider":                                false,
		"__relay_internal__pv__CometUFICommentAutoTranslationTyperelayprovider":                                       "AUTO_TRANSLATE",
		"__relay_internal__pv__IsWorkUserrelayprovider":                                                               false,
		"__relay_internal__pv__CometUFICommentAvatarStickerAnimatedImagerelayprovider":                                false,
		"__relay_internal__pv__CometUFICommentActionLinksRewriteEnabledrelayprovider":                                 true,
		"__relay_internal__pv__CometUFICommentActionLinkStableIDsrelayprovider":                                       false,
		"__relay_internal__pv__ShowWorkplaceAgentAttributionrelayprovider":                                            false,
	}
	var data messengerStoryMediaData
	code, err := messengerStoryRead(ctx, login, graphql.StoryBucketQuery, vars, &data)
	if err != nil {
		return "", "", code, err
	}
	mediaURL, kind := data.find(bucketID, itemID)
	if mediaURL == "" {
		return "", "", code, MessengerStoryDiagnostic{Reason: "missing_path_at_media"}
	}
	return mediaURL, kind, code, nil
}

func (data messengerStoryMediaData) find(bucketID, itemID string) (string, string) {
	for _, bucket := range data.Nodes {
		if bucket.ID != bucketID {
			continue
		}
		for _, edges := range [][]messengerStoryEdge[messengerMediaItem]{bucket.Stories.Edges, bucket.WithNotes.Edges} {
			for _, edge := range edges {
				if edge.Node.ID != itemID {
					continue
				}
				for _, attachment := range edge.Node.Attachments {
					media := attachment.Media
					for _, rendition := range media.VideoDelivery.Result.Progressive {
						if rendition.URL != "" {
							return rendition.URL, "video"
						}
					}
					if media.PlayableURL != "" {
						return media.PlayableURL, "video"
					}
					if media.Image.URI != "" {
						return media.Image.URI, "image"
					}
				}
			}
		}
	}
	return "", ""
}

func MessengerMarkStorySeen(ctx context.Context, login *bridgev2.UserLogin, bucketID, itemID string, permit StoryReceiptPermit) (WhatsAppStoryReceipt, int, error) {
	if login == nil {
		return WhatsAppReceiptDisconnected, 0, nil
	}
	client, ok := login.Client.(*meta.MetaClient)
	if !ok || client.Client == nil || !client.Client.IsAuthenticatedAndLoaded() {
		return WhatsAppReceiptDisconnected, 0, nil
	}
	actor, err := client.Client.GetCurrentAccount()
	if err != nil || actor == nil || actor.GetFBID() <= 0 || bucketID == "" || itemID == "" {
		return WhatsAppReceiptUnavailable, 0, nil
	}
	actorID := strconv.FormatInt(actor.GetFBID(), 10)
	token := sha256.Sum256([]byte(actorID + "\x00" + bucketID + "\x00" + itemID))
	vars := map[string]any{
		"input": map[string]string{
			"actor_id": actorID, "bucket_id": bucketID, "story_id": itemID,
			"client_mutation_id": strconv.FormatUint(binary.BigEndian.Uint64(token[:8]), 10),
		},
		"scale": 2,
	}
	if !permit() {
		return WhatsAppReceiptWithheld, 0, nil
	}
	var data messengerStorySeenData
	status, err := messengerStoryRead(ctx, login, graphql.StorySeenMutation, vars, &data)
	if err != nil {
		return WhatsAppReceiptUnconfirmed, status, err
	}
	if !data.matches(bucketID, itemID) {
		return WhatsAppReceiptUnconfirmed, status, MessengerStoryDiagnostic{Reason: "missing_path_at_seen_ack"}
	}
	return WhatsAppReceiptSubmitted, status, nil
}

type messengerStorySeenData struct {
	Update *struct {
		Bucket struct {
			ID string `json:"id"`
		} `json:"bucket"`
		Story struct {
			ID string `json:"id"`
		} `json:"story"`
	} `json:"direct_message_thread_update_seen_state"`
}

func (d messengerStorySeenData) matches(bucketID, itemID string) bool {
	return d.Update != nil && d.Update.Bucket.ID == bucketID && d.Update.Story.ID == itemID
}

func messengerStoryRead(ctx context.Context, login *bridgev2.UserLogin, operation string, vars map[string]any, data any) (int, error) {
	if login == nil {
		return 0, ErrMessengerStorySession
	}
	client, ok := login.Client.(*meta.MetaClient)
	if !ok || client.Client == nil || !client.Client.IsAuthenticatedAndLoaded() {
		return 0, ErrMessengerStorySession
	}
	response, body, err := client.Client.GetHTTP().MakeGraphQLRequest(ctx, operation, vars)
	var status int
	if response != nil {
		status = response.StatusCode
	}
	if errors.Is(err, httpclient.ErrGraphQLReadBodyTooLarge) {
		return status, MessengerStoryDiagnostic{Reason: "body_too_large"}
	}
	if err != nil {
		return status, MessengerStoryDiagnostic{Reason: "transport_error"}
	}
	if response == nil {
		return status, MessengerStoryDiagnostic{Reason: "transport_error"}
	}
	if status/100 == 3 && messengerStoryVerificationPath(response.Header.Get("Location")) {
		return status, MessengerStoryDiagnostic{Reason: "challenge_redirect", cause: ErrMessengerStoryChallenge}
	}
	return status, decodeMessengerStoryResponse(status, body, data)
}

// MessengerStoryDiagnostic exposes only fixed reasons, classes and recognized envelope keys.
type MessengerStoryDiagnostic struct {
	Reason string
	Class  string
	Code   int
	Keys   []string
	cause  error
}

func (d MessengerStoryDiagnostic) Error() string { return d.Reason }
func (d MessengerStoryDiagnostic) Unwrap() error {
	if d.cause != nil {
		return d.cause
	}
	return ErrMessengerStoryResponse
}

func messengerStoryVerificationPath(location string) bool {
	u, err := url.Parse(location)
	if err != nil {
		return false
	}
	path := strings.TrimSuffix(u.Path, "/")
	return path == "/checkpoint" || strings.HasPrefix(path, "/checkpoint/") ||
		path == "/challenge" || strings.HasPrefix(path, "/challenge/")
}

func decodeMessengerStoryResponse(status int, body []byte, data any) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status/100 == 3:
		return MessengerStoryDiagnostic{Reason: "http_error", Class: "auth_or_permission", cause: ErrMessengerStorySession}
	case status == http.StatusTooManyRequests:
		return MessengerStoryDiagnostic{Reason: "http_error", Class: "rate_limit", cause: ErrMessengerStoryRateLimit}
	case status != http.StatusOK:
		return MessengerStoryDiagnostic{Reason: "http_error"}
	}

	fields, root, frames, streamErr := decodeMessengerRelay(body)
	if streamErr != nil && len(frames) == 0 {
		reason := "not_json"
		if first := bytes.TrimSpace(body); len(first) > 0 && (first[0] == '{' || first[0] == '[') {
			reason = "parse_error"
		}
		return MessengerStoryDiagnostic{Reason: reason}
	}
	var diag MessengerStoryDiagnostic
	for _, key := range []string{"data", "errors", "error", "__ar", "errorSummary", "errorDescription", "extensions", "incremental", "label", "path", "payload", "redirectTo", "hasNext"} {
		if _, ok := fields[key]; ok {
			diag.Keys = append(diag.Keys, key)
		}
	}
	var provider types.ErrorResponse
	var partial *MessengerStoryDiagnostic
	for _, frame := range frames {
		var part types.ErrorResponse
		if json.Unmarshal(frame, &part) != nil {
			streamErr = errors.New("invalid Relay errors")
			continue
		}
		if provider.ErrorCode == 0 {
			provider.ErrorCode = part.ErrorCode
		}
		if messengerStoryVerificationPath(part.RedirectTo) {
			provider.RedirectTo = part.RedirectTo
		}
		provider.Errors = append(provider.Errors, part.Errors...)
	}
	if provider.ErrorCode != 0 || len(provider.Errors) != 0 || messengerStoryVerificationPath(provider.RedirectTo) {
		diag.Reason, diag.Code = "graphql_errors", provider.ErrorCode
		if messengerStoryVerificationPath(provider.RedirectTo) {
			diag.Class, diag.cause = "challenge", ErrMessengerStoryChallenge
			return diag
		}
		if provider.ErrorCode == types.ErrPleaseLogIn.ErrorCode {
			diag.Class, diag.cause = "auth_or_permission", ErrMessengerStorySession
		}
		for _, issue := range provider.Errors {
			if issue == nil {
				continue
			}
			if diag.Code == 0 {
				diag.Code = issue.Code
			}
			message := strings.ToLower(issue.Message + " " + issue.Summary + " " + issue.Description)
			switch {
			case strings.Contains(message, "checkpoint required"), strings.Contains(message, "challenge required"),
				strings.Contains(message, "checkpoint_required"), strings.Contains(message, "challenge_required"):
				diag.Class, diag.cause = "challenge", ErrMessengerStoryChallenge
				return diag
			case strings.Contains(message, "rate limit"), strings.Contains(message, "too many requests"), strings.Contains(message, "rate_limit"):
				diag.Class, diag.cause = "rate_limit", ErrMessengerStoryRateLimit
			case diag.Class != "":
				continue
			case strings.Contains(message, "variable"):
				diag.Class = "variable"
			case strings.Contains(message, "doc_id"), strings.Contains(message, "document id"), strings.Contains(message, "persisted query"):
				diag.Class = "document"
			case issue.RequiresReauth, strings.Contains(message, "log in"), strings.Contains(message, "permission"):
				diag.Class, diag.cause = "auth_or_permission", ErrMessengerStorySession
			}
		}
		if diag.Class == "" {
			diag.Class = messengerErrorSeverity(provider.Errors)
		}
		// Relay responses often carry non-critical field errors next to usable data. Only a
		// session, rate-limit or top-level provider error stops the read; otherwise the data
		// below decides, and the provider errors explain a missing path.
		if diag.cause != nil || provider.ErrorCode != 0 || root == nil || diag.Class == "variable" || diag.Class == "document" {
			return diag
		}
		errorsSeen := diag
		partial = &errorsSeen
		diag = MessengerStoryDiagnostic{Keys: diag.Keys}
	}
	if streamErr != nil && partial == nil {
		diag.Reason = "parse_error"
		return diag
	}
	if root == nil {
		diag.Reason = "empty_data"
		if _, ok := fields["data"]; ok {
			diag.Reason = "null_data"
		}
		return diag
	}
	raw, err := json.Marshal(root)
	if err != nil || json.Unmarshal(raw, data) != nil {
		if partial != nil {
			return *partial
		}
		diag.Reason = "parse_error"
		return diag
	}
	switch result := data.(type) {
	case *messengerStoryTrayData:
		switch {
		case result.Me == nil:
			diag.Reason = messengerRelayMissing(root, "me")
		case result.Me.Buckets == nil:
			me, _ := root["me"].(map[string]any)
			diag.Reason = messengerRelayMissing(me, "unified_stories_buckets")
		case result.Me.Buckets.Edges == nil:
			me, _ := root["me"].(map[string]any)
			buckets, _ := me["unified_stories_buckets"].(map[string]any)
			diag.Reason = messengerRelayMissing(buckets, "edges")
		}
	case *messengerStoryMediaData:
		if result.Nodes == nil {
			diag.Reason = messengerRelayMissing(root, "nodes")
		}
	}
	if diag.Reason != "" {
		if partial != nil {
			return *partial
		}
		return diag
	}
	return nil
}

// messengerErrorSeverity names the provider's own severity for errors no rule classified.
func messengerErrorSeverity(issues []*types.GraphQLError) string {
	class := "unclassified"
	for _, issue := range issues {
		if issue == nil {
			continue
		}
		if !issue.IsNotCritical && !strings.EqualFold(issue.Severity, "WARNING") {
			return class
		}
		class = "non_critical"
	}
	return class
}

func messengerRelayMissing(parent map[string]any, key string) string {
	if _, present := parent[key]; present {
		return "null_path_at_" + key
	}
	return "missing_path_at_" + key
}
