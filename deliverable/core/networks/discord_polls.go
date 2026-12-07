//go:build !no_discord

package networks

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/bwmarrin/discordgo"
	"go.mau.fi/mautrix-discord/pkg/connector"
	"go.mau.fi/mautrix-discord/pkg/discordid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
)

// discordPollFeed bridges Discord messages that hold only a poll. mautrix-discord converts them to
// no parts and drops them (chat-networks.md "Message features"), so mux queues the poll itself,
// under the same message ID, from the gateway's ordered observer. It sends nothing to Discord.
type discordPollFeed struct {
	dc      *connector.DiscordClient
	login   *bridgev2.UserLogin
	mu      sync.Mutex
	queue   []*discordgo.Message
	running bool
}

func (f *discordPollFeed) observe(evt *discordgo.Event) {
	if evt.Type != "MESSAGE_CREATE" {
		return
	}
	created, ok := evt.Struct.(*discordgo.MessageCreate)
	if !ok || created.Message == nil || !discordPollOnly(created.Message) {
		return
	}
	// The observer must not block the gateway reader; routing reads the bridge database.
	f.mu.Lock()
	f.queue = append(f.queue, created.Message)
	if !f.running {
		f.running = true
		go f.drain()
	}
	f.mu.Unlock()
}

func (f *discordPollFeed) drain() {
	for {
		f.mu.Lock()
		batch := f.queue
		f.queue = nil
		if len(batch) == 0 {
			f.running = false
			f.mu.Unlock()
			return
		}
		f.mu.Unlock()
		for _, msg := range batch {
			f.queuePoll(msg)
		}
	}
}

func (f *discordPollFeed) queuePoll(msg *discordgo.Message) {
	ctx := f.login.Log.WithContext(context.Background())
	route, err := f.dc.Route(ctx, msg.ChannelID)
	if err != nil {
		f.login.Log.Warn().Err(err).Msg("Failed to route a Discord poll; the poll is not shown")
		return
	}
	if route == nil || route.PortalKey.ID == "" || msg.Author == nil {
		// A channel the bridge does not show, or a message without an author.
		return
	}
	self := ""
	if f.dc.Session != nil && f.dc.Session.State != nil && f.dc.Session.State.User != nil {
		self = f.dc.Session.State.User.ID
	}
	f.login.QueueRemoteEvent(&simplevent.Message[*discordgo.Message]{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventMessage,
			PortalKey: route.PortalKey,
			Sender: bridgev2.EventSender{IsFromMe: msg.Author.ID == self,
				SenderLogin: discordid.MakeUserLoginID(msg.Author.ID), Sender: discordid.MakeUserID(msg.Author.ID)},
			Timestamp: msg.Timestamp,
		},
		ID:   discordid.MakeMessageID(msg.ID),
		Data: msg,
		ConvertMessageFunc: func(context.Context, *bridgev2.Portal, bridgev2.MatrixAPI, *discordgo.Message) (*bridgev2.ConvertedMessage, error) {
			return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{discordPollPart(msg.Poll)}}, nil
		},
	})
}

// discordPollOnly reports a message that is just a poll, which mautrix-discord drops.
func discordPollOnly(msg *discordgo.Message) bool {
	return msg.Poll != nil && strings.TrimSpace(msg.Content) == "" && len(msg.Attachments) == 0 &&
		len(msg.Embeds) == 0 && len(msg.StickerItems) == 0 && len(msg.MessageSnapshots) == 0
}

// discordPollPart is a poll as a text message carrying its structure and any results Discord
// included, the shape WhatsApp and Signal use.
func discordPollPart(poll *discordgo.Poll) *bridgev2.ConvertedMessagePart {
	question := ""
	if poll.Question.Text != "" {
		question = poll.Question.Text
	}
	lines := make([]string, 0, len(poll.Answers))
	answers := make([]map[string]any, 0, len(poll.Answers))
	for i, a := range poll.Answers {
		text := ""
		if a.Media != nil {
			text = a.Media.Text
		}
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, text))
		answers = append(answers, map[string]any{"id": strconv.Itoa(a.AnswerID), "org.matrix.msc1767.text": text})
	}
	maxSelections := 1
	if poll.AllowMultiselect {
		maxSelections = len(answers)
	}
	extra := map[string]any{
		"org.matrix.msc3381.poll.start": map[string]any{
			"kind": "org.matrix.msc3381.poll.disclosed", "max_selections": maxSelections,
			"question": map[string]any{"org.matrix.msc1767.text": question}, "answers": answers,
		},
	}
	if r := poll.Results; r != nil && len(r.AnswerCounts) > 0 {
		counts := make([]map[string]any, 0, len(r.AnswerCounts))
		total := 0
		for _, c := range r.AnswerCounts {
			if c == nil {
				continue
			}
			counts = append(counts, map[string]any{"id": strconv.Itoa(c.ID), "voters": c.Count, "chosen": c.MeVoted})
			total += c.Count
		}
		// Discord reports counts per answer, not voters; a single-choice poll's sum is its voters.
		if poll.AllowMultiselect {
			total = 0
		}
		extra["io.most.poll.results"] = map[string]any{"total_voters": total, "closed": r.Finalized, "answers": counts}
	}
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{MsgType: event.MsgText,
			Body: strings.TrimSpace("Poll: " + question + "\n" + strings.Join(lines, "\n"))},
		Extra: extra,
	}
}
