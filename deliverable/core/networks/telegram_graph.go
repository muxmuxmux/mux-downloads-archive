//go:build !no_telegram

package networks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	telegram "go.mau.fi/mautrix-telegram/pkg/connector"
	"go.mau.fi/mautrix-telegram/pkg/connector/ids"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/downloader"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// Telegram stories and birthdays for Graph (graph.md "Telegram stories and birthdays"), through the
// login's own gotd client (gotdClient). Listing stories does not mark them seen; only
// telegramMarkStorySeen does, on the user's tap.

func init() {
	Graph.TelegramStories = telegramStories
	Graph.TelegramLoadStory = telegramLoadStory
	Graph.TelegramBirthdays = telegramBirthdays
	Graph.TelegramMarkStorySeen = telegramMarkStorySeen
	Graph.FloodWait = func(err error) (time.Duration, bool) { return tgerr.AsFloodWait(err) }
}

// telegramStoryAuthor applies the friends-only peer scope to push and polling.
func telegramStoryAuthor(loginID networkid.UserLoginID, peer tg.PeerClass) (*tg.PeerUser, bool) {
	user, ok := peer.(*tg.PeerUser)
	if !ok || user == nil || user.UserID <= 0 || ids.MakeUserID(user.UserID) == ids.UserLoginIDToUserID(loginID) {
		return nil, false
	}
	return user, true
}

// SetTelegramStoryUpdates installs the consumer before this bridge starts.
func (c *tgConnector) SetTelegramStoryUpdates(consume func(context.Context, networkid.UserLoginID, TelegramStoryUpdate)) {
	c.StoryUpdates = func(ctx context.Context, login *bridgev2.UserLogin, entities tg.Entities, update tg.UpdateClass) {
		switch u := update.(type) {
		case *tg.UpdateReadStories:
			if peer, ok := telegramStoryAuthor(login.ID, u.Peer); ok && u.MaxID > 0 {
				consume(ctx, login.ID, TelegramStoryUpdate{Story: TelegramStory{UserID: peer.UserID}, MaxReadID: u.MaxID})
			}
		case *tg.UpdateStory:
			peer, ok := telegramStoryAuthor(login.ID, u.Peer)
			if !ok {
				return
			}
			s := TelegramStory{UserID: peer.UserID, KnownOnly: true}
			if user := entities.Users[peer.UserID]; user != nil {
				s.KnownOnly = user.StoriesHidden || (!user.Contact && !user.MutualContact)
				if !user.Min {
					s.AccessHash = user.AccessHash
				}
			}
			if s.AccessHash == 0 {
				if client, ok := login.Client.(*telegram.TelegramClient); ok && client.ScopedStore != nil {
					s.AccessHash, _ = client.ScopedStore.GetAccessHash(ctx, ids.PeerTypeUser, peer.UserID)
				}
			}
			switch item := u.Story.(type) {
			case *tg.StoryItemDeleted:
				s.StoryID, s.Deleted = item.ID, true
			case *tg.StoryItemSkipped:
				s.StoryID, s.Stub = item.ID, true
				s.Date, s.Expire = int64(item.Date)*1000, int64(item.ExpireDate)*1000
			case *tg.StoryItem:
				s.StoryID, s.Caption = item.ID, item.Caption
				s.Date, s.Expire = int64(item.Date)*1000, int64(item.ExpireDate)*1000
				location, mime, _ := storyLocation(item.Media)
				s.Mime, s.Stub = mime, location != nil
			default:
				return
			}
			if s.StoryID > 0 {
				consume(ctx, login.ID, TelegramStoryUpdate{Story: s})
			}
		}
	}
}

// maxStoryPages bounds one poll.
const (
	// maxStoryPages bounds the stories.getAllStories pages one fetch reads.
	maxStoryPages = 3
	// storyFileTimeout bounds one story's download; a slow one is skipped, the story kept without media.
	storyFileTimeout = 45 * time.Second
)

func telegramAPI(login *bridgev2.UserLogin) (*tg.Client, error) {
	tc, ok := login.Client.(*telegram.TelegramClient)
	if !ok || !tc.IsLoggedIn() {
		return nil, errors.New("telegram is not connected")
	}
	cli := gotdClient(tc)
	if cli == nil {
		return nil, errors.New("telegram client unavailable")
	}
	return cli.API(), nil
}

func telegramStories(ctx context.Context, login *bridgev2.UserLogin, maxBytes, maxDownloads int, known map[string]bool) ([]TelegramStory, TelegramCalls, error) {
	var calls TelegramCalls
	api, err := telegramAPI(login)
	if err != nil {
		return nil, calls, err
	}
	hashes := map[int64]int64{}
	var peers []tg.PeerStories
	req := &tg.StoriesGetAllStoriesRequest{}
	var listErr error
	for page := 0; page < maxStoryPages; page++ {
		calls.Lists++
		res, err := api.StoriesGetAllStories(ctx, req)
		if err != nil {
			calls.Partial, listErr = true, err
			break
		}
		all, ok := res.(*tg.StoriesAllStories)
		if !ok {
			calls.Partial = true
			break // not modified
		}
		for _, u := range all.Users {
			if user, ok := u.(*tg.User); ok {
				hashes[user.ID] = user.AccessHash
			}
		}
		peers = append(peers, all.PeerStories...)
		calls.Partial = all.HasMore
		if !all.HasMore || all.State == "" {
			break
		}
		req = &tg.StoriesGetAllStoriesRequest{Next: true, State: all.State}
	}
	var out []TelegramStory
	for _, ps := range peers {
		pu, ok := telegramStoryAuthor(login.ID, ps.Peer)
		if !ok {
			continue
		}
		// Stories the list only stubs ("skipped") are left for a later poll: no per-contact calls.
		for _, it := range ps.Stories {
			s, ok := it.(*tg.StoryItem)
			if !ok {
				if deleted, ok := it.(*tg.StoryItemDeleted); ok {
					out = append(out, TelegramStory{UserID: pu.UserID, StoryID: deleted.ID, Deleted: true})
				} else if stub, ok := it.(*tg.StoryItemSkipped); ok {
					out = append(out, TelegramStory{UserID: pu.UserID, AccessHash: hashes[pu.UserID], StoryID: stub.ID, MaxReadID: ps.MaxReadID,
						Date: int64(stub.Date) * 1000, Expire: int64(stub.ExpireDate) * 1000, Stub: true})
				} else {
					calls.Partial = true
				}
				continue
			}
			st := TelegramStory{UserID: pu.UserID, AccessHash: hashes[pu.UserID], StoryID: s.ID, Date: int64(s.Date) * 1000,
				Expire: int64(s.ExpireDate) * 1000, Caption: s.Caption, MaxReadID: ps.MaxReadID}
			loc, mime, size := storyLocation(s.Media)
			st.Mime = mime
			isKnown := known[fmt.Sprintf("%d:%d", pu.UserID, s.ID)]
			if listErr == nil && loc != nil && !isKnown && calls.Downloads < maxDownloads && (size == 0 || size <= int64(maxBytes)) && ctx.Err() == nil {
				calls.Downloads++
				st.Data, err = downloadStoryMedia(ctx, api, loc, maxBytes)
				if _, flood := tgerr.AsFloodWait(err); flood {
					return out, calls, err
				}
			}
			st.Stub = loc != nil && !isKnown && len(st.Data) == 0
			out = append(out, st)
		}
	}
	return out, calls, listErr
}

func telegramLoadStory(ctx context.Context, login *bridgev2.UserLogin, userID, hash int64, storyID, maxBytes int) (*TelegramStory, error) {
	api, err := telegramAPI(login)
	if err != nil {
		return nil, err
	}
	res, err := api.StoriesGetStoriesByID(ctx, &tg.StoriesGetStoriesByIDRequest{
		Peer: &tg.InputPeerUser{UserID: userID, AccessHash: hash}, ID: []int{storyID}})
	if err != nil {
		return nil, err
	}
	for _, item := range res.Stories {
		switch s := item.(type) {
		case *tg.StoryItemDeleted:
			if s.ID == storyID {
				return &TelegramStory{UserID: userID, StoryID: storyID, Deleted: true}, nil
			}
		case *tg.StoryItem:
			if s.ID != storyID {
				continue
			}
			loc, mime, size := storyLocation(s.Media)
			story := &TelegramStory{UserID: userID, AccessHash: hash, StoryID: storyID,
				Date: int64(s.Date) * 1000, Expire: int64(s.ExpireDate) * 1000, Caption: s.Caption, Mime: mime}
			if loc != nil && (size == 0 || size <= int64(maxBytes)) {
				story.Data, err = downloadStoryMedia(ctx, api, loc, maxBytes)
				if _, flood := tgerr.AsFloodWait(err); flood {
					return nil, err
				}
			}
			return story, nil
		}
	}
	return nil, nil
}

func downloadStoryMedia(ctx context.Context, api *tg.Client, loc tg.InputFileLocationClass, maxBytes int) ([]byte, error) {
	fileCtx, cancel := context.WithTimeout(ctx, storyFileTimeout)
	defer cancel()
	var buf bytes.Buffer
	_, err := downloader.NewDownloader().Download(api, loc).Stream(fileCtx, &limitWriter{w: &buf, n: maxBytes})
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// storyLocation is the file of a story's photo (its largest size) or video.
func storyLocation(m tg.MessageMediaClass) (tg.InputFileLocationClass, string, int64) {
	switch media := m.(type) {
	case *tg.MessageMediaPhoto:
		p, ok := media.Photo.(*tg.Photo)
		if !ok {
			return nil, "", 0
		}
		best, bestPx := "", 0
		for _, sz := range p.Sizes {
			switch v := sz.(type) {
			case *tg.PhotoSize:
				if v.W*v.H > bestPx {
					best, bestPx = v.Type, v.W*v.H
				}
			case *tg.PhotoSizeProgressive:
				if v.W*v.H > bestPx {
					best, bestPx = v.Type, v.W*v.H
				}
			}
		}
		if best == "" {
			return nil, "", 0
		}
		return &tg.InputPhotoFileLocation{ID: p.ID, AccessHash: p.AccessHash, FileReference: p.FileReference, ThumbSize: best},
			"image/jpeg", 0
	case *tg.MessageMediaDocument:
		d, ok := media.Document.(*tg.Document)
		if !ok {
			return nil, "", 0
		}
		return &tg.InputDocumentFileLocation{ID: d.ID, AccessHash: d.AccessHash, FileReference: d.FileReference},
			d.MimeType, d.Size
	}
	return nil, "", 0
}

// limitWriter stops a download that grows past n bytes.
type limitWriter struct {
	w interface{ Write([]byte) (int, error) }
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if len(p) > l.n {
		return 0, fmt.Errorf("story media larger than the limit")
	}
	l.n -= len(p)
	return l.w.Write(p)
}

func telegramBirthdays(ctx context.Context, login *bridgev2.UserLogin) ([]TelegramBirthday, error) {
	api, err := telegramAPI(login)
	if err != nil {
		return nil, err
	}
	res, err := api.ContactsGetBirthdays(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TelegramBirthday, 0, len(res.Contacts))
	for _, c := range res.Contacts {
		b := TelegramBirthday{UserID: c.ContactID, Day: c.Birthday.Day, Month: c.Birthday.Month}
		if y, ok := c.Birthday.GetYear(); ok {
			b.Year = y
		}
		out = append(out, b)
	}
	return out, nil
}

func telegramMarkStorySeen(ctx context.Context, login *bridgev2.UserLogin, userID, accessHash int64, storyID int, permit StoryReceiptPermit) error {
	api, err := telegramAPI(login)
	if err != nil {
		return err
	}
	if !permit() {
		return nil
	}
	_, err = api.StoriesReadStories(ctx, &tg.StoriesReadStoriesRequest{Peer: &tg.InputPeerUser{UserID: userID, AccessHash: accessHash},
		MaxID: storyID})
	return err
}

func telegramFetchBio(ctx context.Context, login *bridgev2.UserLogin, portalID networkid.PortalID) (ProfileAboutSnapshot, error) {
	peer, userID, _, err := ids.ParsePortalID(portalID)
	if err != nil || peer != ids.PeerTypeUser || userID <= 0 {
		return ProfileAboutSnapshot{}, fmt.Errorf("this is not a Telegram person")
	}
	client, ok := login.Client.(*telegram.TelegramClient)
	if !ok || client.ScopedStore == nil {
		return ProfileAboutSnapshot{}, fmt.Errorf("Telegram is not connected")
	}
	if ids.UserLoginIDToUserID(login.ID) == ids.MakeUserID(userID) {
		return ProfileAboutSnapshot{}, fmt.Errorf("this is your own Telegram profile")
	}
	hash, err := client.ScopedStore.GetAccessHash(ctx, peer, userID)
	if err != nil {
		return ProfileAboutSnapshot{}, err
	}
	api, err := telegramAPI(login)
	if err != nil {
		return ProfileAboutSnapshot{}, err
	}
	res, err := api.UsersGetFullUser(ctx, &tg.InputUser{UserID: userID, AccessHash: hash})
	if err != nil {
		return ProfileAboutSnapshot{}, err
	}
	if res.FullUser.ID != userID {
		return ProfileAboutSnapshot{}, fmt.Errorf("Telegram returned a different profile")
	}
	return ProfileAboutSnapshot{NativeID: string(ids.MakeUserID(userID)), Text: res.FullUser.About}, nil
}

// SetTelegramGroupReadOutbox installs the consumer of "someone read up to here" in groups and
// channels, which names no reader (chat-networks.md "Message features"), before this bridge starts.
func (c *tgConnector) SetTelegramGroupReadOutbox(consume func(context.Context, networkid.PortalKey, networkid.MessageID)) {
	c.GroupReadOutbox = func(ctx context.Context, _ *bridgev2.UserLogin, portal networkid.PortalKey, upTo networkid.MessageID) {
		consume(ctx, portal, upTo)
	}
}
