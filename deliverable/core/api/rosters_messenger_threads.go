package api

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/store"
)

// The Messenger part of the history pass (directory.md "History pass"): every chat thread in the
// inbox, older and older, with its name and participants, never its messages. Each page is a
// one-off request whose answer only this job reads, so the bridge's own thread list and cursor are
// untouched.

const (
	rosterMessengerThreads = "messenger.threads"
	threadsPause           = 30 * time.Minute
	threadsDay             = 10
	// threadsCanaryKey holds the first page's threads that had no chat; threadsUnsafeKey is set for
	// good when one of them got a chat after the read.
	threadsCanaryKey = "roster/messenger.threads/canary"
	threadsUnsafeKey = "roster/messenger.threads/unsafe"
	threadsCanaryMax = 20
	// threadsStart is the activity time the first page is read before: now and everything earlier.
	threadsStart = 9999999999999
)

// threadsCursor is where the pass is: the oldest thread read, its activity time, and the count.
type threadsCursor struct {
	key, ts, read int64
}

func parseThreadsCursor(s string) threadsCursor {
	c := threadsCursor{ts: threadsStart}
	if s == "" {
		return c
	}
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return c
	}
	c.key, _ = strconv.ParseInt(parts[0], 10, 64)
	c.ts, _ = strconv.ParseInt(parts[1], 10, 64)
	c.read, _ = strconv.ParseInt(parts[2], 10, 64)
	return c
}

func (c threadsCursor) String() string { return fmt.Sprintf("%d:%d:%d", c.key, c.ts, c.read) }

// messengerThread is one thread of a page.
type messengerThread struct {
	key      int64
	group    bool
	name     string
	activity int64
	members  []messengerFriend
}

// messengerThreadPage reads one page: the threads worth keeping, and where the next page starts.
// Marketplace, page and bot threads, folders, and threads outside the inbox (requests, spam,
// archived by Messenger as hidden) are left out.
func messengerThreadPage(t *table.LSTable, self int64) (threads []messengerThread, next threadsCursor, more bool) {
	if t == nil {
		return nil, next, false
	}
	names := map[int64]string{}
	for _, c := range t.LSVerifyContactRowExists {
		if c.Name != "" {
			names[c.ContactId] = c.Name
		}
	}
	members := map[int64][]int64{}
	for _, p := range t.LSAddParticipantIdToGroupThread {
		if p.ContactId != 0 && p.ContactId != self && !slices.Contains(members[p.ThreadKey], p.ContactId) {
			members[p.ThreadKey] = append(members[p.ThreadKey], p.ContactId)
		}
	}
	for _, th := range t.LSDeleteThenInsertThread {
		if next.ts == 0 || th.LastActivityTimestampMs < next.ts {
			next.key, next.ts = th.ThreadKey, th.LastActivityTimestampMs
		}
		if th.ParentThreadKey != -1 && th.ParentThreadKey != 0 {
			continue
		}
		if th.FolderName != "" && th.FolderName != "inbox" {
			continue
		}
		mt := messengerThread{key: th.ThreadKey, name: th.ThreadName, activity: th.LastActivityTimestampMs}
		switch {
		case th.ThreadType == table.AI_BOT:
			continue
		case th.ThreadType.IsOneToOne():
			other := th.ThreadKey
			if other == self || other == 0 {
				continue
			}
			mt.members = []messengerFriend{{id: other, name: names[other]}}
		case th.ThreadType == table.GROUP_THREAD || th.ThreadType == table.TINCAN_GROUP_DISAPPEARING ||
			th.ThreadType == table.CARRIER_MESSAGING_GROUP || th.ThreadType == table.ENCRYPTED_OVER_WA_GROUP:
			mt.group = true
			for _, id := range members[th.ThreadKey] {
				mt.members = append(mt.members, messengerFriend{id: id, name: names[id]})
			}
		default:
			continue // Marketplace, rooms, folders, pages
		}
		if len(mt.members) > 0 {
			threads = append(threads, mt)
		}
	}
	for _, r := range t.LSUpsertSyncGroupThreadsRange {
		if r.ParentThreadKey == -1 || r.ParentThreadKey == 0 {
			more = r.HasMoreBefore
			if r.MinThreadKey != 0 {
				next.key, next.ts = r.MinThreadKey, r.MinLastActivityTimestampMS
			}
		}
	}
	return threads, next, more
}

// threads reads one page of the Messenger inbox's threads.
func (r *messengerRoster) threads(ctx context.Context, cursor string) (directory.RosterStep, error) {
	if unsafe, _ := r.c.Store.SourceState(ctx, r.accountID, threadsUnsafeKey); unsafe != "" {
		return directory.RosterStep{Done: true}, nil
	}
	if cursor != "" && !r.canaryHolds(ctx) {
		return directory.RosterStep{Done: true}, nil
	}
	cur := parseThreadsCursor(cursor)
	resp, err := r.client.Client.ExecuteTasks(ctx, &socket.FetchThreadsTask{
		ParentThreadKey:            -1,
		ReferenceThreadKey:         cur.key,
		ReferenceActivityTimestamp: cur.ts,
		SyncGroup:                  1,
	})
	if err != nil {
		return directory.RosterStep{}, directory.Classify(err)
	}
	self := metaid.ParseUserLoginID(r.login.ID)
	threads, next, more := messengerThreadPage(resp, self)
	var canary []string
	for _, th := range threads {
		conv := r.conversationOf(ctx, th)
		if conv == 0 && cursor == "" && len(canary) < threadsCanaryMax {
			canary = append(canary, strconv.FormatInt(th.key, 10)+":"+strconv.FormatBool(th.group))
		}
		g := store.RosterGroup{NativeID: strconv.FormatInt(th.key, 10), Title: th.name, ConversationID: conv}
		if th.group {
			g.Size = len(th.members) + 1
		} else {
			g.Kind, g.Size, g.Title = "dm", 2, ""
		}
		for _, m := range th.members {
			id, err := r.mx.EnsureRosterIdentity(ctx, r.accountID, metaid.MakeUserID(m.id), m.name, "member")
			if err != nil {
				return directory.RosterStep{}, err
			}
			g.Members = append(g.Members, id)
		}
		// Seen at its last activity, so a thread from 2019 counts for 2019.
		if err = r.c.Store.ApplyRoster(ctx, store.RosterRead{AccountID: r.accountID, Now: th.activity, Groups: []store.RosterGroup{g}}); err != nil {
			return directory.RosterStep{}, err
		}
	}
	if cursor == "" {
		if err = r.c.Store.SetSourceStateJSON(ctx, r.accountID, threadsCanaryKey, canary); err != nil {
			return directory.RosterStep{}, err
		}
	}
	next.read = cur.read + int64(len(threads))
	r.c.log.Info().Str("account", r.accountID).Int("threads", len(threads)).Bool("more", more).Msg("Read Messenger threads")
	step := directory.RosterStep{Changed: len(threads) > 0, Read: next.read, Reached: next.ts}
	if !more || next.ts == 0 || (next.key == cur.key && next.ts == cur.ts) {
		step.Done = true
		return step, nil
	}
	step.Next = next.String()
	return step, nil
}

// conversationOf is the thread's chat in mux, 0 when it has none.
func (r *messengerRoster) conversationOf(ctx context.Context, th messengerThread) int64 {
	if r.br == nil {
		return 0
	}
	key := networkid.PortalKey{ID: metaid.MakeFBPortalID(th.key)}
	if r.br.Config.SplitPortals || !th.group {
		key.Receiver = r.login.ID
	}
	portal, err := r.br.GetExistingPortalByKey(ctx, key)
	if err != nil || portal == nil || portal.MXID == "" {
		return 0
	}
	id, _, err := r.c.Store.ConversationIDByNativeID(ctx, string(portal.MXID))
	if err != nil {
		return 0
	}
	return id
}

// canaryHolds checks that reading the first page created no chat: a thread that had none must
// still have none. Otherwise the pass stops for good (safety.md: these reads never open a chat).
func (r *messengerRoster) canaryHolds(ctx context.Context) bool {
	var canary []string
	if _, err := r.c.Store.SourceStateJSON(ctx, r.accountID, threadsCanaryKey, &canary); err != nil {
		return false
	}
	for _, c := range canary {
		k, g, _ := strings.Cut(c, ":")
		key, _ := strconv.ParseInt(k, 10, 64)
		if r.conversationOf(ctx, messengerThread{key: key, group: g == "true"}) != 0 {
			r.c.log.Warn().Str("account", r.accountID).Msg("Reading Messenger threads opened a chat; stopping the history pass")
			_ = r.c.Store.SetSourceState(ctx, r.accountID, threadsUnsafeKey, "1")
			return false
		}
	}
	return true
}
