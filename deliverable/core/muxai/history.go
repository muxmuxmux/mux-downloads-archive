package muxai

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"most/core/sources"
	"most/core/store"
)

// Network is the network ID of the mux assistant (mux-ai.md "Network declarations").
const Network = "muxai"

// HostAccountID is the one account row of the mux assistant network. It holds the conversation; the
// provider accounts behind the contact are credentials listed in its settings, never rows.
const HostAccountID = Network + ":assistant"

// ConversationNativeID is the native ID of the one mux assistant conversation.
const ConversationNativeID = HostAccountID + "/chat"

// Title is the contact's and the conversation's name (mux-ai.md "Name").
const Title = "mux"

// legacyTitle is the name earlier versions stored on the account and the conversation.
const legacyTitle = "Mux AI"

// Item kinds in the Store. Messages render as ordinary bubbles; cards are tool, approval,
// compaction, usage and rule cards.
const (
	StoreKindMessage = "message"
	StoreKindCard    = "muxai_card"
)

// payload is the stored item payload: an ordinary text body for the timeline, plus the
// provider-neutral history item.
type payload struct {
	MsgType  string       `json:"msgtype,omitempty"`
	Body     string       `json:"body,omitempty"`
	FileName string       `json:"filename,omitempty"`
	URL      string       `json:"url,omitempty"`
	Info     *payloadInfo `json:"info,omitempty"`
	GeoURI   string       `json:"geo_uri,omitempty"`
	MuxAI    Item         `json:"muxai"`
}

// payloadInfo is a file message's Matrix-style info, so an attachment renders like a photo or
// file in any other chat.
type payloadInfo struct {
	MimeType string `json:"mimetype,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Width    int    `json:"w,omitempty"`
	Height   int    `json:"h,omitempty"`
}

// History is the Store-backed Session for the mux assistant conversation.
type History struct {
	Store *store.Store
	Sink  sources.Sink
	// ConvID is the conversation, from EnsureHost.
	ConvID int64
	// BlobURI returns the content URI of a stored blob, for an attachment's timeline item.
	BlobURI func(hash string) string
	mu      sync.Mutex
	now     func() time.Time
}

// EnsureHost creates the mux assistant account row and its conversation when missing and returns the
// conversation ID.
func EnsureHost(ctx context.Context, st *store.Store) (int64, error) {
	if err := st.UpsertAccount(ctx, &store.Account{ID: HostAccountID, Kind: Network, Network: Network,
		RemoteName: Title, State: "CONNECTED"}); err != nil {
		return 0, err
	}
	id, created, err := st.EnsureConversation(ctx, ConversationNativeID, HostAccountID, "dm")
	if err == nil && created {
		err = st.SetConversationTitle(ctx, id, Title)
	}
	if err == nil {
		err = RenameLegacyTitle(ctx, st)
	}
	return id, err
}

// RenameLegacyTitle renames the account and the conversation from the name earlier versions
// stored to Title. It changes only rows that still hold that exact name, so it is idempotent and
// leaves a title the user chose alone. Core runs it when it opens the Store.
func RenameLegacyTitle(ctx context.Context, st *store.Store) error {
	if _, err := st.DB.ExecContext(ctx, `UPDATE most_account SET remote_name = ? WHERE id = ? AND remote_name = ?`,
		Title, HostAccountID, legacyTitle); err != nil {
		return err
	}
	_, err := st.DB.ExecContext(ctx, `UPDATE most_conversation SET title = ? WHERE native_id = ? AND title = ?`,
		Title, ConversationNativeID, legacyTitle)
	return err
}

func (h *History) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// Items returns the conversation's history items in order. Items deleted in the app are gone
// from the Store and so from the payload; redacted ones are hidden.
func (h *History) Items(ctx context.Context) ([]Item, error) {
	rows, err := h.Store.DB.QueryContext(ctx, `
		SELECT id, payload, relation_type FROM most_item
		WHERE conversation_id = ? AND kind IN (?, ?) AND relation_type = ''
		ORDER BY ts, id`, h.ConvID, StoreKindMessage, StoreKindCard)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		var id int64
		var raw []byte
		var rel string
		if err := rows.Scan(&id, &raw, &rel); err != nil {
			return nil, err
		}
		var p payload
		if json.Unmarshal(raw, &p) != nil || p.MuxAI.Kind == "" {
			continue
		}
		out = append(out, p.MuxAI)
	}
	return out, rows.Err()
}

// Append stores one history item. User and assistant text are messages; everything else is a
// card. Timestamps are strictly increasing so history order is stable.
func (h *History) Append(ctx context.Context, it Item) error {
	_, err := h.insert(ctx, it, false)
	return err
}

func (h *History) insert(ctx context.Context, it Item, notify bool) (*store.Item, error) {
	if h.ConvID == 0 {
		return nil, errors.New("the mux assistant conversation is missing")
	}
	h.mu.Lock()
	ts := h.clock().UnixMilli()
	var last int64
	_ = h.Store.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(ts), 0) FROM most_item WHERE conversation_id = ?`, h.ConvID).Scan(&last)
	if ts <= last {
		ts = last + 1
	}
	p := payload{MuxAI: it}
	kind := StoreKindCard
	summary := cardSummary(it)
	if it.Kind == KindUser || it.Kind == KindAssistant {
		kind, p.MsgType, p.Body, summary = StoreKindMessage, "m.text", it.Text, it.Text
	}
	blobRef := ""
	if a := it.Attachment; a != nil && it.Kind == KindUser {
		summary = h.attachmentPayload(&p, a)
		blobRef = a.Blob
	}
	raw, _ := json.Marshal(p)
	si := &store.Item{AccountID: HostAccountID, ConversationID: h.ConvID, Kind: kind,
		NativeID: ConversationNativeID + "/" + it.ID, EventType: "m.room.message",
		FromMe: it.Kind == KindUser, TS: ts, Summary: summary, Payload: raw, BlobRef: blobRef}
	_, err := h.Store.InsertItem(ctx, si, notify)
	h.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if h.Sink != nil {
		h.Sink.ItemAdded(ctx, si, notify)
		h.Sink.ConversationChanged(ctx, h.ConvID)
	}
	return si, nil
}

// attachmentPayload fills an attachment's timeline fields like a photo, file or location message
// in other chats and returns its one-line summary.
func (h *History) attachmentPayload(p *payload, a *Attachment) string {
	switch a.Kind {
	case AttachLocation:
		p.MsgType, p.Body = "m.location", "Location"
		if a.Location != nil {
			p.GeoURI = "geo:" + strconv.FormatFloat(a.Location.Lat, 'f', 6, 64) + "," +
				strconv.FormatFloat(a.Location.Lon, 'f', 6, 64)
			if l := strings.TrimSpace(a.Location.Label); l != "" {
				p.Body = l
			}
		}
		if p.Body == "Location" {
			return "Location"
		}
		return "Location: " + p.Body
	case AttachImage:
		p.MsgType = "m.image"
	default:
		p.MsgType = "m.file"
	}
	p.Body, p.FileName = a.Name, a.Name
	p.Info = &payloadInfo{MimeType: a.Mime, Size: a.Size, Width: a.Width, Height: a.Height}
	if h.BlobURI != nil && a.Blob != "" {
		p.URL = h.BlobURI(a.Blob)
	}
	if a.Kind == AttachImage {
		return "Photo"
	}
	return "File: " + a.Name
}

// AppendNotify stores an item that counts as unread and notifies (an assistant reply that
// finished while the user was elsewhere, a rule card).
func (h *History) AppendNotify(ctx context.Context, it Item) error {
	_, err := h.insert(ctx, it, true)
	return err
}

// UpdateCard rewrites a stored card's item (an approval's state).
func (h *History) UpdateCard(ctx context.Context, it Item) error {
	raw, _ := json.Marshal(payload{MuxAI: it})
	var id int64
	if err := h.Store.DB.QueryRowContext(ctx, `SELECT id FROM most_item WHERE native_id = ?`,
		ConversationNativeID+"/"+it.ID).Scan(&id); err != nil {
		return err
	}
	if err := h.Store.SetItemPayload(ctx, id, raw); err != nil {
		return err
	}
	if h.Sink != nil {
		h.Sink.ItemChanged(ctx, h.ConvID, ConversationNativeID+"/"+it.ID)
	}
	return nil
}

// cardSummary is the card's one-line text for the hub and search. It never carries tool data,
// only the tool name or host text.
func cardSummary(it Item) string {
	switch it.Kind {
	case KindToolCall:
		return "Used " + it.Tool
	case KindToolResult:
		if it.IsError {
			return it.Tool + " did not run"
		}
		return it.Tool + " finished"
	case KindCompaction:
		return "Earlier messages summarized for the model"
	}
	return it.Text
}

// Stats are the conversation's totals for the mux profile (core-api.md "muxai.usage").
type Stats struct {
	Replies              int   `json:"replies"`
	ModelCalls           int   `json:"model_calls"`
	InputTokens          int   `json:"input_tokens"`
	OutputTokens         int   `json:"output_tokens"`
	TotalTokens          int   `json:"total_tokens"`
	CachedTokens         int   `json:"cached_tokens"`
	ReasoningTokens      int   `json:"reasoning_tokens"`
	Summaries            int   `json:"summaries"`
	LastSummaryTS        int64 `json:"last_summary_ts"`
	MessagesAfterSummary int   `json:"messages_after_summary"`
}

// Stats sums the reported token use of the stored history and describes its latest valid
// compaction entry: when it was written and how many messages came after the item it covers.
func (h *History) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	rows, err := h.Store.DB.QueryContext(ctx, `
		SELECT ts, payload FROM most_item
		WHERE conversation_id = ? AND kind IN (?, ?) AND relation_type = ''
		ORDER BY ts, id`, h.ConvID, StoreKindMessage, StoreKindCard)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	type entry struct {
		ts int64
		it Item
	}
	var items []entry
	for rows.Next() {
		var ts int64
		var raw []byte
		if err := rows.Scan(&ts, &raw); err != nil {
			return st, err
		}
		var p payload
		if json.Unmarshal(raw, &p) != nil || p.MuxAI.Kind == "" {
			continue
		}
		items = append(items, entry{ts, p.MuxAI})
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	start := 0
	for i, e := range items {
		it := e.it
		if it.Kind == KindAssistant {
			st.Replies++
		}
		if it.Usage != nil && it.Usage.reported() {
			u := it.Usage.withTotal()
			st.ModelCalls++
			st.InputTokens += u.InputTokens
			st.OutputTokens += u.OutputTokens
			st.TotalTokens += u.TotalTokens
			st.CachedTokens += u.CachedTokens
			st.ReasoningTokens += u.ReasoningTokens
		}
		if it.Kind == KindCompaction && !it.Invalid && !it.Hidden {
			st.Summaries++
			st.LastSummaryTS = e.ts
			// The messages after the covered item; after the entry itself when that item is gone.
			start = i + 1
			for j := i - 1; j >= 0; j-- {
				if items[j].it.ID == it.CoversTo {
					start = j + 1
					break
				}
			}
		}
	}
	for _, e := range items[start:] {
		if (e.it.Kind == KindUser || e.it.Kind == KindAssistant) && !e.it.Hidden {
			st.MessagesAfterSummary++
		}
	}
	return st, nil
}
