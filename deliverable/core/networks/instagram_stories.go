//go:build !no_instagram

package networks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"

	"mime"
	"net/http"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/igconnector"
	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"

	"go.mau.fi/mautrix-meta/pkg/messagix/responses"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
	"maunium.net/go/mautrix/bridgev2"
)

const instagramStoryTrayURL = "https://www.instagram.com/api/v1/feed/reels_tray/"

var (
	ErrInstagramStorySession   = errors.New("Instagram Stories session unavailable or challenged")
	ErrInstagramStoryRateLimit = errors.New("Instagram Stories rate limited")
	ErrInstagramStoryResponse  = errors.New("Instagram Stories response unavailable")
)

func instagramStoryClient(login *bridgev2.UserLogin) (*instameow.Client, error) {
	if login != nil {
		if ig, ok := login.Client.(*igconnector.IGClient); ok && ig.Client != nil {
			client := ig.Client
			if session := client.GetCookies(); session != nil && session.Get(cookies.IGCookieSessionID) != "" {
				return client, nil
			}
		}
	}
	return nil, ErrInstagramStorySession
}

// InstagramStoryOwnID is the provider user ID, distinct from the bridge login's FBID.
func InstagramStoryOwnID(login *bridgev2.UserLogin) string {
	client, err := instagramStoryClient(login)
	if err != nil {
		return ""
	}
	return client.GetCookies().Get(cookies.IGCookieDSUserID)
}

// InstagramStoryIdentity maps a provider user ID to the canonical bridge FBID.
func InstagramStoryIdentity(ctx context.Context, login *bridgev2.UserLogin, providerID, fbid string) string {
	if fbid != "" {
		return fbid
	}
	if login == nil {
		return ""
	}
	client, ok := login.Client.(*igconnector.IGClient)
	if !ok || client.Main == nil || client.Main.DB == nil {
		return ""
	}
	id, err := client.Main.DB.GetFBIDForIGUser(ctx, providerID)
	if err != nil || id <= 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

// InstagramStoryTray reads the existing login's tray without sending a view receipt.
// The caller owns request spacing and must stop on a session error.
func InstagramStoryTray(ctx context.Context, login *bridgev2.UserLogin) (InstagramTray, string, int, error) {
	client, err := instagramStoryClient(login)
	if err != nil {
		return InstagramTray{}, "preflight", 0, err
	}
	var diagnostic instagramHTTPDiagnostics
	status, body, err := instagramReadOnce(ctx, client, http.MethodGet, instagramStoryTrayURL, nil, nil, &diagnostic, nil)
	tray := InstagramTray{}
	stage := "request"
	if err == nil {
		if status == http.StatusOK {
			stage = "parse"
		}
		tray, err = parseInstagramStoryTray(status, body)
	}
	tray.HeaderNames, tray.ContentType = diagnostic.headerNames, diagnostic.contentType
	return tray, stage, status, err
}

type InstagramStoryBackoff struct{ Wait time.Duration }

func (e InstagramStoryBackoff) Error() string { return ErrInstagramStoryRateLimit.Error() }
func (e InstagramStoryBackoff) Unwrap() error { return ErrInstagramStoryRateLimit }

func instagramReadOnce(ctx context.Context, client *instameow.Client, method, endpoint string, form url.Values, extra http.Header, diagnostic *instagramHTTPDiagnostics, permit StoryReceiptPermit) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, ErrInstagramStoryResponse
	}
	transport := client.GetHTTP()
	if transport == nil || transport.GetHTTPClient() == nil {
		return 0, nil, ErrInstagramStorySession
	}
	request.Header = transport.BuildHeaders(true, false)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Requested-With", "XMLHttpRequest")
	request.Header.Set("Referer", "https://www.instagram.com/")
	if request.URL.Host == "www.instagram.com" {
		applyInstagramWebHeaders(request.Header, client.GetCookies().Get(cookies.IGCookieCSRFToken), client.GetCookies().GetWWWClaim())
	}
	if request.Header.Get("X-IG-App-ID") == "" {
		request.Header.Set("X-IG-App-ID", "936619743392459")
	}
	for key, values := range extra {
		request.Header[key] = values
	}
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	}
	httpClient := *transport.GetHTTPClient()
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if diagnostic != nil {
		diagnostic.headerNames = instagramHeaderNames(request.Header)
	}
	if permit != nil && !permit() {
		return 0, nil, errInstagramStoryReceiptWithheld
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return 0, nil, ErrInstagramStoryResponse
	}
	defer response.Body.Close()
	if diagnostic != nil {
		diagnostic.contentType = instagramContentType(response.Header.Get("Content-Type"))
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return response.StatusCode, nil, InstagramStoryBackoff{Wait: instagramRetryAfter(response.Header.Get("Retry-After"), time.Now())}
	}
	const responseLimit = 4 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if err != nil || len(body) > responseLimit {
		return response.StatusCode, nil, ErrInstagramStoryResponse
	}
	return response.StatusCode, body, nil
}

type instagramHTTPDiagnostics struct {
	headerNames []string
	contentType string
}

func applyInstagramWebHeaders(headers http.Header, csrf, claim string) {
	headers.Set("Origin", "https://www.instagram.com")
	headers.Set("Referer", "https://www.instagram.com/")
	headers.Set("Sec-Fetch-Site", "same-origin")
	headers.Set("Sec-Fetch-Mode", "cors")
	headers.Set("Sec-Fetch-Dest", "empty")
	headers.Set("X-CSRFToken", csrf)
	if claim == "" {
		claim = "0"
	}
	headers.Set("X-IG-WWW-Claim", claim)
	headers.Set("X-ASBD-ID", useragent.ASBDID)
	headers.Set("X-IG-App-ID", "936619743392459")
}

func instagramHeaderNames(headers http.Header) []string {
	var names []string
	for _, name := range []string{"Accept", "Cookie", "Origin", "Referer", "Sec-Fetch-Site", "Sec-Fetch-Mode",
		"Sec-Fetch-Dest", "User-Agent", "X-ASBD-ID", "X-CSRFToken", "X-IG-App-ID", "X-IG-WWW-Claim", "X-Requested-With"} {
		if headers.Get(name) != "" {
			names = append(names, name)
		}
	}
	return names
}

func instagramContentType(value string) string {
	if value == "" {
		return "none"
	}
	kind, _, _ := mime.ParseMediaType(value)
	switch {
	case kind == "application/json" || strings.HasSuffix(kind, "+json"):
		return "json"
	case kind == "text/html" || kind == "application/xhtml+xml":
		return "html"
	case strings.HasPrefix(kind, "text/"):
		return "text"
	default:
		return "other"
	}
}

func instagramRetryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if deadline, err := http.ParseTime(value); err == nil && deadline.After(now) {
		return deadline.Sub(now)
	}
	return 0
}

// InstagramTray reports decoded entries and counts before per-entry filtering.
type InstagramTray struct {
	Reels                      []responses.ReelInfo
	Returned, Items, Malformed int
	ParseReason                string
	HeaderNames                []string
	ContentType                string
}

func instagramJSONBody(body []byte) []byte {
	body = bytes.TrimSpace(body)
	return bytes.TrimSpace(bytes.TrimPrefix(body, httpclient.AntiJSPrefix))
}

func instagramInvalidJSONReason(body []byte) string {
	switch {
	case len(body) == 0:
		return "empty_body"
	case body[0] == '<':
		return "html_body"
	case bytes.HasPrefix(body, []byte{0x1f, 0x8b}):
		return "gzip_body"
	default:
		return "invalid_json"
	}
}

func parseInstagramStoryTray(status int, body []byte) (InstagramTray, error) {
	body = instagramJSONBody(body)
	if err := instagramResponseError(status, body); err != nil {
		if status == http.StatusOK && errors.Is(err, ErrInstagramStoryResponse) {
			reason := "invalid_metadata"
			if !json.Valid(body) {
				reason = instagramInvalidJSONReason(body)
			}
			return InstagramTray{ParseReason: reason}, err
		}
		return InstagramTray{}, err
	}
	var envelope struct {
		Tray   json.RawMessage `json:"tray"`
		Status string          `json:"status"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return InstagramTray{ParseReason: "unexpected_envelope"}, ErrInstagramStoryResponse
	}
	if envelope.Status != "" && envelope.Status != "ok" {
		return InstagramTray{ParseReason: "provider_status"}, ErrInstagramStoryResponse
	}
	var rows []json.RawMessage
	if len(envelope.Tray) == 0 {
		return InstagramTray{ParseReason: "missing_tray"}, ErrInstagramStoryResponse
	}
	if json.Unmarshal(envelope.Tray, &rows) != nil || rows == nil {
		return InstagramTray{ParseReason: "invalid_tray"}, ErrInstagramStoryResponse
	}
	out := InstagramTray{Returned: len(rows)}
	for _, raw := range rows {
		reel, count, malformed, ok := decodeInstagramTrayReel(raw)
		out.Items += count
		out.Malformed += malformed
		if ok {
			out.Reels = append(out.Reels, reel)
		}
	}
	return out, nil
}

// Only decode fields needed for discovery. Lazy media uses a separate response.
func decodeInstagramTrayReel(raw json.RawMessage) (responses.ReelInfo, int, int, bool) {
	var entry struct {
		ID     json.Number `json:"id"`
		Type   string      `json:"reel_type"`
		Seen   json.Number `json:"seen"`
		SeenAt json.Number `json:"seen_at"`
		Latest json.Number `json:"latest_reel_media"`
		Expiry json.Number `json:"expiring_at"`
		User   *struct {
			ID       json.Number `json:"id"`
			PK       json.Number `json:"pk"`
			PKID     json.Number `json:"pk_id"`
			FBID     json.Number `json:"fbid_v2"`
			Name     string      `json:"full_name"`
			Username string      `json:"username"`
		} `json:"user"`
		Items []json.RawMessage `json:"items"`
	}
	err := json.Unmarshal(raw, &entry)
	count := max(1, len(entry.Items))
	if err != nil || entry.User == nil {
		return responses.ReelInfo{}, count, count, false
	}
	reel := responses.ReelInfo{ID: entry.ID, ReelType: entry.Type, Seen: instagramTraySeconds(entry.Seen),
		LatestReelMedia: instagramTraySeconds(entry.Latest), ExpiringAt: instagramTraySeconds(entry.Expiry),
		User: &responses.User{ID: entry.User.ID.String(), Pk: entry.User.PK, PkID: entry.User.PKID.String(),
			FbidV2: entry.User.FBID.String(), FullName: entry.User.Name, Username: entry.User.Username}}
	if reel.Seen == 0 {
		reel.Seen = instagramTraySeconds(entry.SeenAt)
	}
	if entry.ID == "" {
		for _, authorID := range []json.Number{entry.User.PK, entry.User.PKID, entry.User.ID} {
			if authorID != "" {
				reel.ID = authorID
				break
			}
		}
	}
	for _, rawItem := range entry.Items {
		var item *struct {
			ID     string      `json:"id"`
			PK     json.Number `json:"pk"`
			Taken  json.Number `json:"taken_at"`
			Expiry json.Number `json:"expiring_at"`
		}
		if json.Unmarshal(rawItem, &item) != nil || item == nil {
			// Keep the position so the projector counts this item as malformed.
			reel.Items = append(reel.Items, nil)
			continue
		}
		reel.Items = append(reel.Items, &responses.ReelItem{Items: responses.Items{
			ID: item.ID, Pk: item.PK, TakenAt: instagramTraySeconds(item.Taken),
		}, ExpiringAt: instagramTraySeconds(item.Expiry)})
	}
	return reel, count, 0, true
}

func instagramTraySeconds(number json.Number) int {
	value, err := number.Float64()
	if err != nil || value <= 0 || value >= 1e11 {
		return 0
	}
	return int(value)
}

// InstagramStoryDenied is a bare redirect, 401 or 403 with no challenge or checkpoint body.
// It counts as a session error but defers reads instead of stopping them for good.
type InstagramStoryDenied struct{ Status int }

func (e InstagramStoryDenied) Error() string { return ErrInstagramStorySession.Error() }
func (e InstagramStoryDenied) Unwrap() error { return ErrInstagramStorySession }

func instagramResponseError(status int, body []byte) error {
	denied := status >= 300 && status < 400 || status == http.StatusUnauthorized || status == http.StatusForbidden
	if denied && len(bytes.TrimSpace(body)) == 0 {
		return InstagramStoryDenied{Status: status}
	}
	if status == http.StatusTooManyRequests {
		return ErrInstagramStoryRateLimit
	}
	var envelope struct {
		Message       string                     `json:"message"`
		ErrorType     string                     `json:"error_type"`
		Challenge     json.RawMessage            `json:"challenge"`
		CheckpointURL string                     `json:"checkpoint_url"`
		Errors        []struct{ Message string } `json:"errors"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		if denied {
			return InstagramStoryDenied{Status: status}
		}
		return ErrInstagramStoryResponse
	}
	detail := envelope.Message + " " + envelope.ErrorType
	for _, issue := range envelope.Errors {
		detail += " " + issue.Message
	}
	detail = strings.ToLower(detail)
	if strings.Contains(detail, "feedback_required") || strings.Contains(detail, "rate_limit") ||
		strings.Contains(detail, "please wait a few minutes") {
		return ErrInstagramStoryRateLimit
	}
	if envelope.CheckpointURL != "" || len(envelope.Challenge) > 0 && string(envelope.Challenge) != "null" ||
		strings.Contains(detail, "challenge") || strings.Contains(detail, "checkpoint") || strings.Contains(detail, "login_required") {
		return ErrInstagramStorySession
	}
	if denied {
		return InstagramStoryDenied{Status: status}
	}
	if status != http.StatusOK {
		return ErrInstagramStoryResponse
	}
	return nil
}

const instagramStoryMediaURL = "https://www.instagram.com/api/v1/feed/reels_media/"

// InstagramReelRead reports the media request's outcome without provider values.
type InstagramReelRead struct {
	Status      int
	Stage       string
	ParseReason string
	HeaderNames []string
	ContentType string
}

// InstagramStoryReel retrieves one known tray reel with the same linked login. It uses the
// web client's POST form, since the logged-in GET of this endpoint no longer returns reels.
func InstagramStoryReel(ctx context.Context, login *bridgev2.UserLogin, reelID, mediaID string) (*responses.ReelInfo, InstagramReelRead, error) {
	read := InstagramReelRead{Stage: "preflight"}
	client, err := instagramStoryClient(login)
	if err != nil {
		return nil, read, err
	}
	web := instagramWebState(client)
	form := instagramReelForm(reelID, mediaID, web)
	if form == nil {
		read.ParseReason = "missing_web_state"
		return nil, read, ErrInstagramStoryResponse
	}
	extra := http.Header{}
	if web.rolloutHash != "" {
		extra.Set("X-Instagram-AJAX", web.rolloutHash)
	}
	if web.sessionID != "" {
		extra.Set("X-Web-Session-ID", web.sessionID)
	}
	var diagnostic instagramHTTPDiagnostics
	read.Stage = "request"
	status, body, err := instagramReadOnce(ctx, client, http.MethodPost, instagramStoryMediaURL, form, extra, &diagnostic, nil)
	read.Status, read.HeaderNames, read.ContentType = status, diagnostic.headerNames, diagnostic.contentType
	if err != nil {
		return nil, read, err
	}
	if status == http.StatusOK {
		read.Stage = "parse"
	}
	reel, reason, err := parseInstagramStoryReel(reelID, status, body)
	read.ParseReason = reason
	return reel, read, err
}

type instagramWeb struct{ dtsg, jazoest, rolloutHash, sessionID string }

// instagramWebState reads the tokens the bridge already loaded from instagram.com.
func instagramWebState(client *instameow.Client) instagramWeb {
	raw, err := client.DumpState()
	if err != nil || len(raw) == 0 {
		return instagramWeb{}
	}
	var state struct {
		Configs *struct {
			Jazoest            string
			WebSessionID       string
			BrowserConfigTable *struct {
				DTSGInitData struct {
					Token string `json:"token"`
				}
				DTSGInitialData struct {
					Token string `json:"token"`
				}
				InstagramWebPushInfo struct {
					RolloutHash string `json:"rollout_hash"`
				}
			}
		}
	}
	if json.Unmarshal(raw, &state) != nil || state.Configs == nil {
		return instagramWeb{}
	}
	web := instagramWeb{jazoest: state.Configs.Jazoest, sessionID: state.Configs.WebSessionID}
	if table := state.Configs.BrowserConfigTable; table != nil {
		web.dtsg, web.rolloutHash = table.DTSGInitData.Token, table.InstagramWebPushInfo.RolloutHash
		if web.dtsg == "" {
			web.dtsg = table.DTSGInitialData.Token
		}
	}
	return web
}

func instagramReelForm(reelID, mediaID string, web instagramWeb) url.Values {
	if n, err := strconv.ParseUint(reelID, 10, 64); err != nil || n == 0 || web.dtsg == "" {
		return nil
	}
	ids, _ := json.Marshal([]string{reelID})
	form := url.Values{"reel_ids": {string(ids)}, "fb_dtsg": {web.dtsg}}
	if web.jazoest != "" {
		form.Set("jazoest", web.jazoest)
	}
	if n, err := strconv.ParseUint(mediaID, 10, 64); err == nil && n > 0 {
		form.Set("media_id", mediaID)
	}
	return form
}

func parseInstagramStoryReel(reelID string, status int, body []byte) (*responses.ReelInfo, string, error) {
	body = instagramJSONBody(body)
	if err := instagramResponseError(status, body); err != nil {
		if status == http.StatusOK && errors.Is(err, ErrInstagramStoryResponse) && !json.Valid(body) {
			return nil, instagramInvalidJSONReason(body), err
		}
		return nil, "", err
	}
	var reels responses.ReelInfoResponse
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&reels) != nil {
		return nil, "unexpected_envelope", ErrInstagramStoryResponse
	}
	if reels.Status != "ok" {
		return nil, "provider_status", ErrInstagramStoryResponse
	}
	if reel, ok := reels.Reels[reelID]; ok {
		if reel.ID == nil {
			reel.ID = reelID
		}
		return &reel, "", nil
	}
	for _, reel := range reels.ReelsMedia {
		if fmt.Sprint(reel.ID) == reelID {
			return &reel, "", nil
		}
	}
	if len(reels.Reels) == 0 && len(reels.ReelsMedia) == 0 {
		return nil, "empty_reels", ErrInstagramStoryResponse
	}
	return nil, "reel_not_returned", ErrInstagramStoryResponse
}
