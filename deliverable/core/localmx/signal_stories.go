//go:build !no_signal

package localmx

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	signal "go.mau.fi/mautrix-signal/pkg/connector"
	"go.mau.fi/mautrix-signal/pkg/libsignalgo"
	"go.mau.fi/mautrix-signal/pkg/signalid"
	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/events"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/store"
)

func (c *Connector) ReceiveSignalStory(ctx context.Context, client *signal.SignalClient, story *events.Story) error {
	now := uint64(time.Now().UnixMilli())
	if story.Message == nil || story.RecipientUpdate || story.FromSentSync || story.Sender == uuid.Nil ||
		story.Timestamp > now || now-story.Timestamp >= uint64((24*time.Hour).Milliseconds()) {
		return nil
	}
	if client.Client.Store.DeviceData.AccountRecord.GetStoriesDisabled() || story.Sender == client.Client.Store.ACI {
		return nil
	}
	login := client.UserLogin
	account := AccountID(c.BridgeID, login.ID)
	if existing, err := c.Store.GetAccount(ctx, account); err != nil {
		return err
	} else if existing == nil {
		if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Network: c.Network, Kind: "chat",
			BridgeID: c.BridgeID, LoginID: string(login.ID)}); err != nil {
			return err
		}
	}
	scope := "signal-story"
	var groupRoom string
	if group := story.Message.GetGroup(); group != nil {
		key := group.GetMasterKey()
		if len(key) != libsignalgo.GroupMasterKeyLength {
			return nil
		}
		gid, err := client.Client.StoreMasterKey(ctx, types.SerializedGroupMasterKey(base64.StdEncoding.EncodeToString(key)))
		if err != nil {
			return err
		}
		state, _, err := client.Client.RetrieveGroupByID(ctx, gid, group.GetRevision())
		if err != nil {
			return err
		}
		own, author := false, false
		for _, member := range state.Members {
			own = own || member.ACI == client.Client.Store.ACI
			author = author || member.ACI == story.Sender
		}
		if state.Terminated || !own || !author {
			return nil
		}
		portal := networkid.PortalKey{ID: signalid.MakeGroupPortalID(gid)}
		if client.Main.Bridge.Config.SplitPortals {
			portal.Receiver = login.ID
		}
		groupRoom = string(RoomIDFor(c.BridgeID, portal))
		scope += ":" + string(gid)
	}
	native := fmt.Sprintf("signal-story:%s:%s:%d", login.ID, story.Sender, story.Timestamp)
	if item, err := c.Store.ItemByNativeID(ctx, native); err != nil || item != nil {
		return err
	}
	kind, content, mime, blob := "text", story.Message.GetTextAttachment().GetText(), "", ""
	if file := story.Message.GetFileAttachment(); file != nil {
		mime = file.GetContentType()
		kind, _, _ = strings.Cut(mime, "/")
		if (kind != "image" && kind != "video") || file.GetSize() == 0 || file.GetSize() > 100<<20 {
			return nil
		}
		downloadCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		tmp, err := c.Blobs.TempFile()
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		_, downloadErr := signalmeow.DownloadAttachmentWithPointer(downloadCtx, file, nil, tmp)
		closeErr := tmp.Close()
		if downloadErr != nil {
			return downloadErr
		}
		if closeErr != nil {
			return closeErr
		}
		blob, err = c.Blobs.PutFile(tmp.Name())
		if err != nil {
			return err
		}
		content = file.GetCaption()
	} else if content == "" {
		previewURL := story.Message.GetTextAttachment().GetPreview().GetUrl()
		address, err := url.Parse(previewURL)
		if err != nil || address.Hostname() == "" || (address.Scheme != "https" && address.Scheme != "http") {
			return nil
		}
		content = previewURL
	}
	sender, err := c.ensureIdentity(ctx, signalid.MakeUserID(story.Sender))
	if err != nil {
		return err
	}
	room := RoomIDFor(c.BridgeID, networkid.PortalKey{ID: networkid.PortalID(scope), Receiver: login.ID})
	conversation, _, err := c.Store.EnsureConversation(ctx, string(room), account, store.KindStoryFeed)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"kind": kind, "mime": mime, "group_room": groupRoom,
		"allows_replies": story.Message.GetAllowsReplies()})
	if err != nil {
		return err
	}
	inserted, err := c.Store.InsertItem(ctx, &store.Item{
		AccountID: account, ConversationID: conversation, Kind: store.KindStory, NativeID: native,
		EventType: "signal.story", SenderIdentityID: &sender, TS: int64(story.Timestamp), Summary: content,
		Payload: payload, BlobRef: blob,
	}, false)
	if inserted && c.StoriesChanged != nil {
		c.StoriesChanged()
	}
	return err
}
