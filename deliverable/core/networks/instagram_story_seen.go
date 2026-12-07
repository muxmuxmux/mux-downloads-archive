//go:build !no_instagram

package networks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"maunium.net/go/mautrix/bridgev2"
)

var errInstagramStoryReceiptWithheld = errors.New("Instagram story receipt withheld")

func InstagramMarkStorySeen(ctx context.Context, login *bridgev2.UserLogin, owner, reel, media string, taken time.Time, permit StoryReceiptPermit) (WhatsAppStoryReceipt, error) {
	client, err := instagramStoryClient(login)
	if err != nil {
		return WhatsAppReceiptDisconnected, nil
	}
	if client.GetCookies().Get(cookies.IGCookieCSRFToken) == "" || owner == client.GetCookies().Get(cookies.IGCookieDSUserID) {
		return WhatsAppReceiptUnavailable, nil
	}
	form := instagramSeenForm(owner, reel, media, taken.Unix(), time.Now().Unix())
	if form == nil || permit == nil {
		return WhatsAppReceiptUnavailable, nil
	}
	status, body, err := instagramReadOnce(ctx, client, http.MethodPost,
		"https://www.instagram.com/api/v1/stories/reel/seen", form, nil, nil, permit)
	if errors.Is(err, errInstagramStoryReceiptWithheld) {
		return WhatsAppReceiptWithheld, nil
	}
	if err != nil {
		return WhatsAppReceiptUnconfirmed, err
	}
	body = instagramJSONBody(body)
	if err = instagramResponseError(status, body); err != nil {
		return WhatsAppReceiptUnconfirmed, err
	}
	var response struct{ Status string }
	if json.Unmarshal(body, &response) != nil || response.Status != "ok" {
		return WhatsAppReceiptUnconfirmed, nil
	}
	return WhatsAppReceiptSubmitted, nil
}

func instagramSeenForm(owner, reel, media string, taken, seen int64) url.Values {
	for _, id := range []string{owner, reel, media} {
		if n, err := strconv.ParseUint(id, 10, 64); err != nil || n == 0 {
			return nil
		}
	}
	if taken <= 0 || taken > seen {
		return nil
	}
	return url.Values{
		"reelMediaId": {media}, "reelMediaOwnerId": {owner}, "reelId": {reel},
		"reelMediaTakenAt": {strconv.FormatInt(taken, 10)}, "viewSeenAt": {strconv.FormatInt(seen, 10)},
	}
}
