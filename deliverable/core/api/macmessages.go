package api

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"most/core/people"
	"most/core/store"
)

const macMessagesAccount = "imessage:device"

type macMessage struct {
	Row     int64    `json:"row"`
	GUID    string   `json:"guid"`
	Chat    string   `json:"chat"`
	Title   string   `json:"title"`
	Group   bool     `json:"group"`
	Sender  string   `json:"sender"`
	Members []string `json:"members"`
	FromMe  bool     `json:"from_me"`
	Time    int64    `json:"ts"`
	Body    string   `json:"body"`
	Files   []string `json:"files"`
}

func (c *Core) handleMacMessages(method string, raw json.RawMessage) (any, error) {
	ctx := c.ctx
	cursor, err := c.Store.SourceState(ctx, macMessagesAccount, "cursor")
	if err != nil {
		return nil, err
	}
	after, _ := strconv.ParseInt(cursor, 10, 64)
	if method == "imessage.cursor" {
		return after, nil
	}
	p, err := parse[struct {
		After   int64        `json:"after"`
		Through int64        `json:"through"`
		Region  string       `json:"region"`
		Rows    []macMessage `json:"rows"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if p.After != after || p.Through < after || len(p.Rows) > 512 {
		return nil, errors.New("invalid Messages page")
	}
	for _, row := range p.Rows {
		if row.Row <= after || row.Row > p.Through || len(row.Members) > 128 || len(row.Files) > 32 {
			return nil, errors.New("invalid Messages row")
		}
	}
	if err := c.Store.UpsertAccount(ctx, &store.Account{
		ID: macMessagesAccount, Network: "imessage", Kind: "chat", RemoteName: "On this Mac",
		State: "CONNECTED",
	}); err != nil {
		return nil, err
	}
	changed := false
	for _, row := range p.Rows {
		item, err := c.ingestMacMessage(row, p.Region)
		if err != nil {
			return nil, err
		}
		if item != nil {
			changed = true
			(*sink)(c).ItemAdded(ctx, item, false)
		}
	}
	if err := c.Store.SetSourceState(ctx, macMessagesAccount, "cursor", strconv.FormatInt(p.Through, 10)); err != nil {
		return nil, err
	}
	if changed {
		c.markPeopleDirty()
		c.publishHubChanged()
	}
	c.publishAccount(macMessagesAccount)
	return p.Through, nil
}

func (c *Core) ingestMacMessage(row macMessage, region string) (*store.Item, error) {
	ctx, st := c.ctx, c.Store
	if row.Chat == "" || row.GUID == "" || row.Time <= 0 || (strings.TrimSpace(row.Body) == "" && len(row.Files) == 0) {
		return nil, nil
	}
	native := "imessage/message/" + row.Chat + "/" + row.GUID
	if found, err := st.ItemByNativeID(ctx, native); found != nil || err != nil {
		return nil, err
	}
	kind := "dm"
	title := row.Title
	if row.Group {
		kind = "group"
		if title == "" {
			title = "iMessage group"
		}
	} else if title == "" && len(row.Members) == 1 {
		title = row.Members[0]
	}
	conv, _, err := st.EnsureConversation(ctx, "imessage/chat/"+row.Chat, macMessagesAccount, kind)
	if err != nil {
		return nil, err
	}
	if err = st.SetConversationTitle(ctx, conv, title); err != nil {
		return nil, err
	}
	var sender *int64
	for _, address := range append(row.Members, row.Sender) {
		value, key := people.NormalizePhoneValid(address, region), "phone"
		if strings.Contains(address, "@") {
			value, key = people.NormalizeEmail(address), "email"
		}
		if value == "" {
			continue
		}
		id, _, err := st.EnsureIdentity(ctx, "imessage", key+"/"+value, "")
		if err != nil {
			return nil, err
		}
		if err = st.AddIdentityKey(ctx, id, key, value); err != nil {
			return nil, err
		}
		if err = st.SetIdentityName(ctx, id, value); err != nil {
			return nil, err
		}
		if _, err = people.Resolve(ctx, st, id); err != nil {
			return nil, err
		}
		if err = st.AddConversationIdentity(ctx, conv, id); err != nil {
			return nil, err
		}
		if !row.FromMe && address == row.Sender {
			sender = &id
		}
	}
	body := row.Body
	if len(row.Files) != 0 {
		if body != "" {
			body += "\n"
		}
		body += "Attachments: " + strings.Join(row.Files, ", ")
	}
	payload, err := json.Marshal(map[string]string{"msgtype": "m.text", "body": body})
	if err != nil {
		return nil, err
	}
	item := &store.Item{AccountID: macMessagesAccount, ConversationID: conv, Kind: "message", EventType: "m.room.message",
		NativeID: native, TS: row.Time, FromMe: row.FromMe, SenderIdentityID: sender, Summary: body, Payload: payload}
	saved, err := st.InsertItem(ctx, item, false)
	if !saved {
		return nil, err
	}
	return item, err
}
