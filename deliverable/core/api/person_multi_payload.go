package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/outbound"
	"most/core/people"
	"most/core/store"
)

const personMultiAttachmentLimit = 18 << 20

var personMultiFileKinds = []string{"image", "video", "gif", "audio", "file"}

func personMultiEmailMedia() *MediaFeatures {
	out := &MediaFeatures{Kinds: map[string]*MediaKind{}}
	for _, kind := range personMultiFileKinds {
		out.Kinds[kind] = &MediaKind{MimeTypes: map[string]int{"*/*": 2}, Caption: true, MaxSize: personMultiAttachmentLimit}
	}
	return out
}

func personMultiChatMedia(media *MediaFeatures) *MediaFeatures {
	if media == nil {
		return nil
	}
	out := &MediaFeatures{Kinds: map[string]*MediaKind{}}
	for _, kind := range personMultiFileKinds {
		if advertised := media.Kinds[kind]; advertised != nil {
			cap := *advertised
			cap.RejectedMimeTypes = make([]string, 0, len(cap.rejected))
			for mime := range cap.rejected {
				cap.RejectedMimeTypes = append(cap.RejectedMimeTypes, mime)
			}
			slices.Sort(cap.RejectedMimeTypes)
			if cap.MaxSize <= 0 || cap.MaxSize > personMultiAttachmentLimit {
				cap.MaxSize = personMultiAttachmentLimit
			}
			out.Kinds[kind] = &cap
		}
	}
	return out
}

func personMultiRouteMedia(conv *store.Conversation, media *MediaFeatures) *MediaFeatures {
	out := personMultiChatMedia(media)
	if out != nil && (kdeconnectConversation(conv) || localsendConversation(conv)) {
		for _, kind := range out.Kinds {
			if len(kind.MimeTypes) == 0 {
				kind.MimeTypes = map[string]int{"*/*": 2}
			}
		}
	}
	return out
}

func personMultiAddressAllowed(a DirectAddressRoute) bool {
	return blastAddressAllowed(a) || a.Network == "googlechat" && a.Kind == directEmail &&
		a.Address != "" && composeAddress(a.Address) == a.Address ||
		a.Kind == directIdentity && a.Address != "" && isChatNetwork(a.Network) && !isEmailNetwork(a.Network)
}

func parsePersonMultiAddress(key string) (DirectAddressRoute, bool) {
	route, ok := decodeBlastAddressID(key)
	return route, ok && personMultiAddressAllowed(route)
}

func (c *Core) personMultiPayloadRoutes(p personMultiSendParams) (map[string]*store.BroadcastRecipient, []store.PersonMultiSendRoute, error) {
	person, err := c.people.Person(c.ctx, p.PersonID)
	if err != nil || person == nil {
		return nil, []store.PersonMultiSendRoute{}, err
	}
	if p.ProfileID != store.EverythingProfile {
		profile, err := c.Store.GetProfile(c.ctx, p.ProfileID)
		if err != nil || profile == nil {
			return nil, []store.PersonMultiSendRoute{}, err
		}
	}
	scope, err := c.Store.PersonMultiSendScope(c.ctx, p.PersonID, p.ProfileID)
	if err != nil {
		return nil, nil, err
	}
	convs, _, err := c.Store.PersonConversations(c.ctx, p.PersonID)
	if err != nil {
		return nil, nil, err
	}
	lanes := map[string]*store.BroadcastRecipient{}
	routes := []store.PersonMultiSendRoute{}
	for _, conv := range convs {
		if !scope[conv.ID] {
			continue
		}
		lane, route, err := c.personMultiSendLane(c.ctx, p.PersonID, conv)
		if err != nil {
			return nil, nil, err
		}
		if lane == nil {
			continue
		}
		lane.ProfileID = p.ProfileID
		route.RouteID = store.PersonMultiSendRouteID(lane)
		features, err := c.features(conv.ID)
		if err != nil {
			return nil, nil, err
		}
		if media := personMultiRouteMedia(conv, features.Media); media != nil {
			route.Media = media
		}
		lanes[route.RouteID] = lane
		routes = append(routes, route)
	}
	identityRoutes, err := c.personMultiIdentityRoutes(person, p, routes)
	if err != nil {
		return nil, nil, err
	}
	for _, ir := range identityRoutes {
		lanes[ir.route.RouteID] = ir.lane
		routes = append(routes, ir.route)
	}
	addresses, err := c.directAddressRoutes(p.ProfileID, p.PersonID, "", "")
	if err != nil {
		return nil, nil, err
	}
	for _, address := range addresses {
		if !personMultiAddressAllowed(address) {
			continue
		}
		account, err := c.Store.GetAccount(c.ctx, address.AccountID)
		if err != nil {
			return nil, nil, err
		}
		if account == nil || account.Network != address.Network {
			continue
		}
		route := store.PersonMultiSendRoute{
			RouteID: blastAddressID(address), Network: address.Network, AccountID: account.ID,
			Address: address.Address, Label: address.Address, AccountLabel: personMultiSendAccountLabel(account),
			Email: isEmailNetwork(address.Network),
		}
		if route.Email {
			email := c.gmailByID(account.ID)
			if email == nil || !email.CanSend() || people.MatchEmail(email.Address()) == people.MatchEmail(address.Address) {
				continue
			}
			route.Media = personMultiEmailMedia()
		} else if h, login, err := c.chatLogin(address.Network, account.ID); err == nil {
			if media := personMultiChatMedia(c.dmMediaOf(h, login)); media != nil {
				route.Media = media
			}
		}
		lane := &store.BroadcastRecipient{PersonID: &p.PersonID, ProfileID: p.ProfileID, PersonMultiSend: true,
			Network: route.Network, FrozenAccountID: account.ID, Name: route.Label, ThreadKey: address.Kind, AddressRoute: route.RouteID}
		if route.Email {
			lane.EmailAddress = route.Address
		}
		lanes[route.RouteID] = lane
		routes = append(routes, route)
	}
	return lanes, routes, nil
}

func (c *Core) sendPersonMultiPayload(p personMultiSendParams) (*store.PersonMultiSend, error) {
	request, err := uuid.Parse(p.RequestID)
	if err != nil || request.String() != p.RequestID {
		return nil, errors.New("a stable send request ID is required")
	}
	p.Text, p.Subject = strings.TrimSpace(p.Text), strings.TrimSpace(p.Subject)
	if strings.ContainsAny(p.Subject, "\r\n") || len(p.Subject) > 998 {
		return nil, errors.New("enter a single-line email subject")
	}
	frozen, err := json.Marshal(struct {
		Routes        []string
		Text, Subject string
		Attachment    *mediaParams
	}{p.RouteIDs, p.Text, p.Subject, p.Attachment})
	if err != nil {
		return nil, err
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(frozen))
	key := "send:" + p.RequestID
	cache := &c.personMultiSendReviews
	cache.Lock()
	defer cache.Unlock()
	owner, err := c.Store.PersonMultiSendByReview(c.ctx, key)
	if err != nil {
		return nil, err
	}
	if owner != nil {
		return c.replayPersonMultiPayload(p, owner, fingerprint)
	}
	if len(p.RouteIDs) < 2 || (p.Text == "" && p.Attachment == nil) {
		return nil, errors.New("choose at least two networks and enter a message or attachment")
	}
	lanes, options, err := c.personMultiPayloadRoutes(p)
	if err != nil {
		return nil, err
	}
	routes := map[string]store.PersonMultiSendRoute{}
	for _, option := range options {
		routes[option.RouteID] = option
	}
	payload := &store.PersonMultiSendPayload{RequestHash: fingerprint, Subject: p.Subject}
	if p.Attachment != nil {
		payload.Attachment, payload.Bytes, err = personMultiReadAttachment(p.Attachment)
		if err != nil {
			return nil, err
		}
	}
	owner = &store.PersonMultiSendOwner{PersonID: p.PersonID, ProfileID: p.ProfileID, Payload: payload}
	chosen := make([]*store.BroadcastRecipient, 0, len(p.RouteIDs))
	seen := map[string]bool{}
	for _, selected := range p.RouteIDs {
		lane, route := lanes[selected], routes[selected]
		network := route.Network
		if route.Email {
			network = "email"
		}
		if lane == nil || seen[network] {
			return nil, errors.New("choose one exact destination per network")
		}
		if !route.Email && strings.HasPrefix(p.Text, "!"+lane.Network) {
			return nil, errors.New("a multi-send cannot send a bridge command")
		}
		if payload.Attachment != nil {
			media, _ := route.Media.(*MediaFeatures)
			if err := personMultiCheckAttachment(media, payload.Attachment, p.Text); err != nil {
				return nil, err
			}
		}
		if err := c.validatePersonMultiSendLane(c.ctx, owner, lane); err != nil {
			return nil, err
		}
		seen[network] = true
		lane.Text = p.Text
		chosen = append(chosen, lane)
	}
	if p.Subject != "" && !seen["email"] {
		return nil, errors.New("choose an email route before adding a subject")
	}
	owner.ID, err = c.Store.CreatePersonMultiSend(c.ctx, *owner, key, p.Text, chosen)
	if err != nil {
		if existing, lookupErr := c.Store.PersonMultiSendByReview(c.ctx, key); lookupErr == nil && existing != nil {
			return c.replayPersonMultiPayload(p, existing, fingerprint)
		}
		return nil, err
	}
	c.clearSubmittedPersonDraft(p.PersonID, p.Text, p.Subject)
	c.wakeBroadcasts()
	c.publish(map[string]any{"type": "broadcasts.changed"})
	return c.personMultiSendResult(p, owner)
}

// personDraftSubjectMark starts the stored subject line of a person composer draft (SubjectDraft).
const personDraftSubjectMark = "\u2063Subject: "

// clearSubmittedPersonDraft deletes the person thread's draft once a multi-send holds its text, so
// the Inbox shows the send instead of a draft (views.md "Hub list"). A draft that no longer
// matches the submission was typed afterwards and stays.
func (c *Core) clearSubmittedPersonDraft(personID int64, text, subject string) {
	key, err := c.draftKey(draftParams{ThreadID: store.PersonThreadID(personID)})
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to find the multi-send draft")
		return
	}
	draft, err := c.getComposerDraft(key)
	if err != nil || draft.Text == "" {
		return
	}
	body, draftSubject := draft.Text, ""
	if rest, ok := strings.CutPrefix(body, personDraftSubjectMark); ok {
		draftSubject, body, _ = strings.Cut(rest, "\n")
	}
	if strings.TrimSpace(body) != text || strings.TrimSpace(draftSubject) != subject {
		return
	}
	if err := c.setComposerDraft(key, store.ComposerDraft{}); err != nil {
		c.log.Warn().Err(err).Msg("Failed to clear the multi-send draft")
	}
}

func (c *Core) replayPersonMultiPayload(p personMultiSendParams, owner *store.PersonMultiSendOwner, fingerprint string) (*store.PersonMultiSend, error) {
	if p.PersonID != owner.PersonID || p.ProfileID != owner.ProfileID {
		return nil, errPersonMultiSendUnavailable
	}
	payload, err := c.Store.PersonMultiSendPayload(c.ctx, owner.ID, false)
	if err != nil {
		return nil, err
	}
	if payload == nil || payload.RequestHash != fingerprint {
		return nil, errors.New("this send request ID was already used")
	}
	return c.personMultiSendResult(p, owner)
}

func personMultiReadAttachment(p *mediaParams) (*store.PersonMultiSendAttachment, []byte, error) {
	if !slices.Contains(personMultiFileKinds, p.Kind) || p.Width < 0 || p.Height < 0 || p.DurationMS < 0 {
		return nil, nil, errors.New("unsupported shared attachment")
	}
	mediaType, _, err := mime.ParseMediaType(p.Mime)
	if err != nil || !strings.Contains(mediaType, "/") || strings.Contains(mediaType, "*") {
		return nil, nil, errors.New("choose a file with a known media type")
	}
	f, err := os.Open(p.Path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > personMultiAttachmentLimit {
		return nil, nil, errors.New("choose a file up to 18 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(f, personMultiAttachmentLimit+1))
	if err != nil {
		return nil, nil, err
	}
	after, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return nil, nil, errors.New("the attachment changed while preparing the send")
	}
	detected, _, _ := mime.ParseMediaType(http.DetectContentType(data))
	expectedFamily, _, _ := strings.Cut(mediaType, "/")
	actualFamily, _, _ := strings.Cut(detected, "/")
	if p.Kind != "file" && detected != "application/octet-stream" && expectedFamily != actualFamily &&
		!(expectedFamily == "audio" && detected == "application/ogg") {
		return nil, nil, errors.New("the attachment data does not match its media type")
	}
	name := filepath.Base(strings.TrimSpace(p.Name))
	if name == "" || name == "." || strings.ContainsAny(name, "\r\n\\") {
		return nil, nil, errors.New("enter a valid attachment name")
	}
	return &store.PersonMultiSendAttachment{Kind: p.Kind, Mime: mediaType, Name: name, Size: int64(len(data)),
		Width: p.Width, Height: p.Height, DurationMS: p.DurationMS}, data, nil
}

func personMultiCheckAttachment(media *MediaFeatures, attachment *store.PersonMultiSendAttachment, body string) error {
	if media == nil || media.Kinds[attachment.Kind] == nil {
		return errors.New("a selected route does not support this attachment kind")
	}
	kind := media.Kinds[attachment.Kind]
	family, _, _ := strings.Cut(attachment.Mime, "/")
	_, exact := kind.MimeTypes[attachment.Mime]
	_, wildcard := kind.MimeTypes[family+"/*"]
	_, anyType := kind.MimeTypes["*/*"]
	if (!exact && !wildcard && !anyType) || kind.rejects(attachment.Mime) {
		return errors.New("a selected route does not support this attachment MIME type")
	}
	if kind.MaxDurationS > 0 && attachment.DurationMS <= 0 {
		return errors.New("this attachment needs a known duration")
	}
	if kind.MaxCaptionLength > 0 && utf8.RuneCountInString(body) > kind.MaxCaptionLength {
		return errors.New("the shared caption exceeds a selected route's length limit")
	}
	return checkMedia(&Features{Media: media}, &mediaParams{Kind: attachment.Kind, Mime: attachment.Mime,
		DurationMS: attachment.DurationMS}, attachment.Size, body != "")
}

var errPersonMultiChatOwnerConflict = errors.New("the direct chat is linked to a different contact")
var errPersonMultiChatChanged = errors.New("the selected account did not return the reviewed direct chat")

func (c *Core) verifiedPersonMultiAddressRoom(ctx context.Context, opened *store.Conversation, route DirectAddressRoute, lane *store.BroadcastRecipient) (*store.Conversation, error) {
	if opened == nil || lane.PersonID == nil || (lane.ConversationID != 0 && lane.ConversationID != opened.ID) {
		return nil, errPersonMultiChatChanged
	}
	read := func() (*store.Conversation, error) {
		conv, err := c.Store.GetConversation(ctx, opened.ID)
		if err != nil {
			return nil, err
		}
		if conv == nil || conv.NativeID != opened.NativeID || conv.Network != route.Network || conv.AccountID != route.AccountID ||
			conv.Kind != "dm" || conv.Request {
			return nil, errPersonMultiChatChanged
		}
		return conv, nil
	}
	conv, err := read()
	if err != nil || conv.ThreadPersonID == nil || *conv.ThreadPersonID == *lane.PersonID {
		return conv, err
	}
	// A chat just started with an identity settles into its person after the room syncs.
	if route.Network != "googlechat" && route.Kind != directIdentity || lane.ConversationID != 0 {
		return nil, errPersonMultiChatOwnerConflict
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, errPersonMultiChatOwnerConflict
			}
			return nil, ctx.Err()
		case <-tick.C:
			conv, err = read()
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, errPersonMultiChatOwnerConflict
			}
			if err != nil || conv.ThreadPersonID != nil && *conv.ThreadPersonID == *lane.PersonID {
				return conv, err
			}
		}
	}
}

func (s *broadcastSender) sendPersonMultiContent(ctx context.Context, conv *store.Conversation, lane *store.BroadcastRecipient) error {
	c := (*Core)(s)
	payload, err := c.Store.PersonMultiSendPayload(ctx, lane.BroadcastID, true)
	if err != nil {
		return err
	}
	if kdeconnectConversation(conv) || localsendConversation(conv) {
		return c.sendPersonMultiDevice(ctx, conv, lane, payload)
	}
	if payload == nil {
		return s.sendBlastChat(ctx, conv, lane.Text)
	}
	if lane.AddressRoute != "" {
		route, ok := parsePersonMultiAddress(lane.AddressRoute)
		if !ok {
			return errPersonMultiSendUnavailable
		}
		if isEmailNetwork(route.Network) {
			account := c.gmailByID(route.AccountID)
			if account == nil {
				return outbound.ErrOffline
			}
			if people.MatchEmail(account.Address()) == people.MatchEmail(route.Address) || lane.PersonID == nil {
				return errPersonMultiSendUnavailable
			}
			_, err := account.SendPersonMulti(ctx, *lane.PersonID, route.Address, payload.Subject, lane.Text, payload.Attachment, payload.Bytes)
			return err
		}
		conv, err = c.openAddressRoute(ctx, route)
		if err != nil {
			return err
		}
		// Room creation can finish before the saved peer identity has settled into its person.
		// Only verify this exact local room while that sync catches up.
		verifyCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		conv, err = c.verifiedPersonMultiAddressRoom(verifyCtx, conv, route, lane)
		cancel()
		if err != nil {
			return err
		}
		if err := c.validateQueuedPersonMultiSend(ctx, lane); err != nil {
			return err
		}
		if err := c.Store.BindPersonMultiSendConversation(ctx, conv.ID, *lane.PersonID, route.AccountID, "dm"); err != nil {
			return err
		}
		bound := *lane
		bound.ConversationID = conv.ID
		if err := c.validateQueuedPersonMultiSend(ctx, &bound); err != nil {
			return err
		}
	}
	if payload.Attachment == nil {
		return s.sendBlastChat(ctx, conv, lane.Text)
	}
	a := payload.Attachment
	if int64(len(payload.Bytes)) != a.Size {
		return errors.New("the saved attachment is no longer available")
	}
	features, err := c.features(conv.ID)
	if err != nil {
		return err
	}
	if features.UnavailableReason != "" {
		return errors.New(features.UnavailableReason)
	}
	if err := personMultiCheckAttachment(personMultiChatMedia(features.Media), a, lane.Text); err != nil {
		return err
	}
	params := &mediaParams{Kind: a.Kind, Mime: a.Mime, Name: a.Name, Caption: lane.Text, Width: a.Width, Height: a.Height, DurationMS: a.DurationMS}
	content, sticker, err := mediaContent(params, a.Size)
	if err != nil {
		return err
	}
	hash, err := c.blobs.Put(payload.Bytes)
	if err != nil {
		return err
	}
	content.URL = c.blobs.URI(hash)
	_, err = c.sendChatEventContext(ctx, conv, localmx.MessageEvent(id.RoomID(conv.NativeID), content, sticker))
	return err
}

type personMultiIdentityRoute struct {
	route store.PersonMultiSendRoute
	lane  *store.BroadcastRecipient
}

// identityRouteChoices picks, for each network where the person has no chat route yet, the exact
// identity and account that can start the 1:1 (views.md "Reply channel"): the first account in the
// profile that can start chats on that network and knows the identity directly.
func identityRouteChoices(person *people.PersonDetail, existing []store.PersonMultiSendRoute, allowed map[string]bool, all bool,
	startAccounts func(network string) []string) []DirectAddressRoute {
	have := map[string]bool{}
	for _, r := range existing {
		have[r.Network] = true
	}
	var out []DirectAddressRoute
	for _, ii := range person.Identities {
		if have[ii.Network] || !isChatNetwork(ii.Network) || isEmailNetwork(ii.Network) || ii.Network == "gmessages" ||
			store.IsInstagramStoryAuthor(ii.Network, ii.NativeID) || store.IsLinkedInArchiveIdentity(ii.Network, ii.NativeID) {
			continue
		}
		for _, account := range startAccounts(ii.Network) {
			if (!all && !allowed[account]) || !identityRouteKnown(ii, account) {
				continue
			}
			out = append(out, DirectAddressRoute{Network: ii.Network, AccountID: account, Kind: directIdentity, Address: ii.NativeID, IdentityID: ii.ID})
			have[ii.Network] = true
			break
		}
	}
	return out
}

// personMultiIdentityRoutes turns the identity route choices into routes and lanes.
func (c *Core) personMultiIdentityRoutes(person *people.PersonDetail, p personMultiSendParams,
	existing []store.PersonMultiSendRoute) ([]personMultiIdentityRoute, error) {
	allowed, all, err := c.Store.ProfileAccounts(c.ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	startAccounts := func(network string) []string {
		var ids []string
		for _, account := range c.chatCaps(network).Accounts {
			if account.StartChat {
				ids = append(ids, account.AccountID)
			}
		}
		return ids
	}
	var out []personMultiIdentityRoute
	for _, address := range identityRouteChoices(person, existing, allowed, all, startAccounts) {
		acc, err := c.Store.GetAccount(c.ctx, address.AccountID)
		if err != nil {
			return nil, err
		}
		if acc == nil || acc.Network != address.Network {
			continue
		}
		label := networkDisplayName(address.Network)
		for _, ii := range person.Identities {
			if ii.ID == address.IdentityID && ii.DisplayName != "" {
				label = ii.DisplayName
			}
		}
		route := store.PersonMultiSendRoute{RouteID: blastAddressID(address), Network: address.Network, AccountID: acc.ID,
			Address: address.Address, Label: label, AccountLabel: personMultiSendAccountLabel(acc)}
		if h, login, err := c.chatLogin(address.Network, acc.ID); err == nil {
			if media := personMultiChatMedia(c.dmMediaOf(h, login)); media != nil {
				route.Media = media
			}
		}
		lane := &store.BroadcastRecipient{PersonID: &p.PersonID, ProfileID: p.ProfileID, PersonMultiSend: true,
			Network: address.Network, FrozenAccountID: acc.ID, Name: label, ThreadKey: directIdentity, AddressRoute: route.RouteID}
		out = append(out, personMultiIdentityRoute{route, lane})
	}
	return out, nil
}
