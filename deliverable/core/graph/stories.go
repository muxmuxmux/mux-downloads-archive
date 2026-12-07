package graph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"most/core/store"
)

// Stories and statuses (graph.md "Stories and statuses"): WhatsApp statuses from the status chat
// the WhatsApp connection already fills, and Telegram stories Graph fetches through the Telegram
// connection. The local view marker is separate from the viewer's provider receipt attempt.

const (
	SourceTGStories   = "tg.stories"
	SourceTGBirthdays = "tg.birthdays"
	PredStory         = "story"
	storyWindow       = 24 * time.Hour
)

func init() {
	Sources = append(Sources,
		Source{ID: SourceTGStories, Name: "Telegram stories", Group: "Stories and statuses",
			Reads: "Your Telegram contacts' active stories (photo, video, caption) and read state from your linked Telegram account. Bounded polls run at most every 45 minutes.",
			Gives: "Each person's current stories and their seen state.", Class: "green",
			Handling: "ingest", Hosts: []string{"Telegram"}, Needs: "Telegram", DefaultOn: true, Stored: true},
		Source{ID: SourceTGBirthdays, Name: "Telegram birthdays", Group: "Contacts and calendar",
			Reads: "Your Telegram contacts' birthdays as they share them, asked at most every 7 hours.",
			Gives: "Birthdays on profiles and as notifications.", Class: "green", Handling: "ingest",
			Hosts: []string{"Telegram"}, Needs: "Telegram", DefaultOn: true, Stored: true},
	)
	for i := range Predicates {
		if Predicates[i].ID == PredBornOn {
			// Telegram's birthday is the person's own; trusted right after the phone card.
			Predicates[i].Trust = append([]string{"user", SourceContacts, SourceTGBirthdays}, Predicates[i].Trust[2:]...)
		}
	}
	Predicates = append(Predicates, Predicate{ID: PredStory, Label: "Story", Many: true, Sensitivity: "normal",
		Trust: []string{SourceTGStories}})
}

// Story is one status or story to play.
type Story struct {
	GroupID  int64  `json:"group_id,omitempty"`
	Author   string `json:"author,omitempty"`
	Key      string `json:"key"`
	PersonID int64  `json:"person_id"`
	Network  string `json:"network"`
	TS       int64  `json:"ts"`
	Expire   int64  `json:"expire,omitempty"`
	Stub     bool   `json:"stub,omitempty"`
	// Kind is text, image or video.
	Kind    string `json:"kind"`
	Text    string `json:"text,omitempty"`
	BlobRef string `json:"blob_ref,omitempty"`
	Mime    string `json:"mime,omitempty"`
	// CanMarkSeen is true when the network takes a seen receipt for it.
	CanMarkSeen      bool `json:"can_mark_seen"`
	Viewed           bool `json:"viewed"`
	ReceiptRequested bool `json:"receipt_requested,omitempty"`
}

const storyReceiptKeyPrefix = "receipt:"

type StoryPreview struct {
	Key         string `json:"key"`
	Kind        string `json:"kind"`
	Text        string `json:"text,omitempty"`
	TS          int64  `json:"ts"`
	Expires     int64  `json:"expires,omitempty"`
	AfterExpiry string `json:"after_expiry,omitempty"`
	// Network is the network of the previewed story or status.
	Network string `json:"network,omitempty"`
	// Status marks a custom status (Slack, Discord, LINE) rather than a story; the hub strip
	// places it in its status tier (views.md "Pinning").
	Status bool `json:"status,omitempty"`
}

// StoryPerson is a person's active sources and the newest story still unseen on this device.
type StoryPerson struct {
	GroupID  int64        `json:"group_id,omitempty"`
	Person   *Person      `json:"person"`
	Networks []string     `json:"networks"`
	UnseenTS int64        `json:"unseen_ts"`
	Preview  StoryPreview `json:"preview"`
}

// TelegramStoryIn is one fetched story, its media already in the blob store.
type TelegramStoryIn struct {
	KnownOnly  bool
	MaxReadID  int
	UserID     int64
	AccessHash int64
	StoryID    int
	Date       int64
	Expire     int64
	Deleted    bool
	Stub       bool
	Caption    string
	Mime       string
	BlobRef    string
}

// IngestTelegramStories reconciles one receiving account. Only a complete snapshot
// can remove stories by omission.
func (g *Graph) IngestTelegramStories(ctx context.Context, accountID string, stories []TelegramStoryIn, complete bool) (bool, error) {
	db, err := g.conn(true)
	if err != nil || !g.SourceOn(ctx, SourceTGStories) {
		return false, nil
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	nowMS := g.now().UnixMilli()
	keep := map[string]bool{}
	changed := false
	for _, s := range stories {
		anchor := fmt.Sprintf("telegram/%d", s.UserID)
		ref := fmt.Sprintf("tg:%s:%d:%d", accountID, s.UserID, s.StoryID)
		if s.Deleted || hidden[anchor] || (s.Expire > 0 && s.Expire <= nowMS) {
			removed, err := deleteObservations(ctx, tx, `source = ? AND source_ref = ?`, SourceTGStories, ref)
			if err != nil {
				return false, err
			}
			changed = changed || removed > 0
			continue
		}
		if s.MaxReadID > 0 {
			advanced, err := advanceTelegramStoryRead(ctx, tx, accountID, s.UserID, s.MaxReadID, nowMS)
			if err != nil {
				return false, err
			}
			changed = changed || advanced
		}
		keep[ref] = true
		var previousBlob string
		var previousStub bool
		var previousHash string
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(raw, '$.blob'), ''), COALESCE(json_extract(raw, '$.stub'), 0), COALESCE(json_extract(raw, '$.access_hash'), '')
   FROM g_observation WHERE source = ? AND source_ref = ? ORDER BY id DESC LIMIT 1`,
			SourceTGStories, ref).Scan(&previousBlob, &previousStub, &previousHash)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if s.KnownOnly && errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if s.AccessHash == 0 {
			s.AccessHash, _ = strconv.ParseInt(previousHash, 10, 64)
		}
		if s.Stub && err == nil && !previousStub && s.Caption == "" && s.Mime == "" {
			continue
		}
		if s.BlobRef == "" {
			s.BlobRef = previousBlob
			if previousBlob != "" {
				s.Stub = false
			}
		}

		raw := map[string]any{"story_id": s.StoryID, "date": s.Date, "expire": s.Expire, "caption": s.Caption, "mime": s.Mime,
			"blob": s.BlobRef, "stub": s.Stub, "access_hash": fmt.Sprint(s.AccessHash), "account": accountID, "user_id": fmt.Sprint(s.UserID)}
		obsID, isNew, err := addObservation(ctx, tx, &Observation{Source: SourceTGStories, AccountID: accountID, SourceRef: ref,
			ObservedTS: s.Date, Extractor: SourceTGStories, ExtractorVersion: 1, Raw: raw})
		if err != nil {
			return false, err
		}
		removed, err := deleteObservations(ctx, tx, `source = ? AND source_ref = ? AND id <> ?`, SourceTGStories, ref, obsID)
		if err != nil {
			return false, err
		}
		changed = changed || removed > 0
		if !isNew {
			continue
		}
		subject, err := ensureEntity(ctx, tx, EntityIdentity, anchor, "")
		if err != nil {
			return false, err
		}
		if _, err = insertClaim(ctx, tx, subject, newClaim{Predicate: PredStory, Value: raw, Method: MethodObserved, Confidence: 1}, obsID, s.Date); err != nil {
			return false, err
		}
		changed = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT source_ref FROM g_observation WHERE source = ? AND account_id = ?
  AND (? OR COALESCE(NULLIF(json_extract(raw, '$.expire'), 0), observed_ts + ?) <= ?)`,
		SourceTGStories, accountID, complete, storyWindow.Milliseconds(), nowMS)
	if err != nil {
		return false, err
	}
	var gone []string
	for rows.Next() {
		var ref string
		if err = rows.Scan(&ref); err != nil {
			rows.Close()
			return false, err
		}
		if !keep[ref] {
			gone = append(gone, ref)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, err
	}
	for _, ref := range gone {
		if _, err = deleteObservations(ctx, tx, `source = ? AND source_ref = ?`, SourceTGStories, ref); err != nil {
			return false, err
		}
		changed = true
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if changed {
		g.dropMoments()
	}
	return changed, nil
}

// TelegramBirthdayIn is one contact's birthday from Telegram.
type TelegramBirthdayIn struct {
	UserID           int64
	Day, Month, Year int
}

// IngestTelegramBirthdays records the birthdays one poll returned. Telegram returns those near
// today, so a missing one is not a removal; a changed one supersedes the old claim.
func (g *Graph) IngestTelegramBirthdays(ctx context.Context, accountID string, bs []TelegramBirthdayIn) (bool, error) {
	db, err := g.conn(true)
	if err != nil || !g.SourceOn(ctx, SourceTGBirthdays) {
		return false, nil
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	nowMS := g.now().UnixMilli()
	changed := false
	for _, b := range bs {
		if b.Month < 1 || b.Month > 12 || b.Day < 1 || b.Day > daysIn(b.Month) {
			continue
		}
		anchor := fmt.Sprintf("telegram/%d", b.UserID)
		if hidden[anchor] {
			continue
		}
		v := map[string]any{"month": b.Month, "day": b.Day}
		if b.Year >= 1900 {
			v["year"] = b.Year
		}
		obsID, isNew, err := addObservation(ctx, tx, &Observation{Source: SourceTGBirthdays, AccountID: accountID, SourceRef: anchor,
			ObservedTS: nowMS, Extractor: SourceTGBirthdays, ExtractorVersion: 1, Raw: v})
		if err != nil {
			return false, err
		}
		if !isNew {
			continue
		}
		subject, err := ensureEntity(ctx, tx, EntityIdentity, anchor, "")
		if err != nil {
			return false, err
		}
		c, err := reconcileClaims(ctx, tx, subject, SourceTGBirthdays, anchor, obsID,
			[]newClaim{{Predicate: PredBornOn, Value: v, Method: MethodStated, Confidence: 1}}, nowMS)
		if err != nil {
			return false, err
		}
		changed = changed || c
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if changed {
		g.dropMoments()
	}
	return changed, nil
}

// PersonStories are a person's statuses and stories of the last 24 hours, oldest first.
func (g *Graph) PersonStories(ctx context.Context, personID int64) ([]Story, error) {
	return g.PersonStoriesInAccounts(ctx, personID, nil)
}

// A nil account set selects Everything. An empty profile selects no provider content.
func (g *Graph) PersonStoriesInAccounts(ctx context.Context, personID int64, accounts map[string]bool) ([]Story, error) {
	out := []Story{}
	if g.State() != StateOn {
		return out, nil
	}
	ps, err := g.loadPeople(ctx, []int64{personID}, nil)
	if err != nil {
		return nil, err
	}
	p := ps.byID[personID]
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	if p == nil || p.hidden(hidden) || p.self {
		return out, nil
	}
	if g.SourceOn(ctx, SourceStatus) {
		ws, err := g.whatsAppStatuses(ctx, []int64{personID}, accounts)
		if err != nil {
			return nil, err
		}
		out = append(out, ws[personID]...)
	}
	if g.SourceOn(ctx, SourceTGStories) {
		ts, err := g.telegramStories(ctx, p.anchors, accounts)
		if err != nil {
			return nil, err
		}
		for _, s := range ts {
			s.PersonID = personID
			out = append(out, s)
		}
	}
	slack, err := g.slackStatuses(ctx, accounts, personID)
	if err != nil {
		return nil, err
	}
	out = append(out, slack[personID]...)
	github, err := g.githubStatuses(ctx, accounts, personID)
	if err != nil {
		return nil, err
	}
	out = append(out, github[personID]...)
	if err := g.metaStories(ctx, accounts, func(_, anchor string, story InstagramStory) {
		for _, a := range p.anchors {
			if a == anchor {
				story.PersonID = personID
				if story.Network == "messenger" {
					story.CanMarkSeen = !story.Stub && story.BlobRef != "" && !story.Viewed
				}
				out = append(out, story.Story)
				break
			}
		}
	}); err != nil {
		return nil, err
	}
	signal, err := g.signalStories(ctx, accounts)
	if err != nil {
		return nil, err
	}
	for _, row := range signal {
		if row.GroupID == 0 && row.PersonID == personID {
			out = append(out, row.Story)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].TS == out[j].TS {
			return out[i].Key < out[j].Key
		}
		return out[i].TS < out[j].TS
	})
	seen, err := g.viewedStories(ctx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Viewed = out[i].Viewed || seen.viewed(out[i].Key)
		out[i].ReceiptRequested = seen.keys[storyReceiptKeyPrefix+out[i].Key] || seen.telegramRead(out[i].Key)
	}
	return out, nil
}

// StoryPeople reports currently available providers and newest locally unseen status per person.
func (g *Graph) StoryPeople(ctx context.Context) ([]StoryPerson, error) {
	return g.StoryPeopleInAccounts(ctx, nil)
}

func (g *Graph) StoryPeopleInAccounts(ctx context.Context, accounts map[string]bool) ([]StoryPerson, error) {
	out := []StoryPerson{}
	if g.State() != StateOn {
		return out, nil
	}
	storiesByPerson := map[int64][]Story{}
	var telegram []Story
	var err error
	if g.SourceOn(ctx, SourceStatus) {
		storiesByPerson, err = g.whatsAppStatuses(ctx, nil, accounts)
		if err != nil {
			return nil, err
		}
	}
	if g.SourceOn(ctx, SourceTGStories) {
		telegram, err = g.telegramStories(ctx, nil, accounts)
		if err != nil {
			return nil, err
		}
	}
	signal, err := g.signalStories(ctx, accounts)
	if err != nil {
		return nil, err
	}
	for _, story := range signal {
		if story.GroupID == 0 {
			storiesByPerson[story.PersonID] = append(storiesByPerson[story.PersonID], story.Story)
		}
	}
	slack, err := g.slackStatuses(ctx, accounts, 0)
	if err != nil {
		return nil, err
	}
	for personID, statuses := range slack {
		storiesByPerson[personID] = append(storiesByPerson[personID], statuses...)
	}
	github, err := g.githubStatuses(ctx, accounts, 0)
	if err != nil {
		return nil, err
	}
	for personID, statuses := range github {
		storiesByPerson[personID] = append(storiesByPerson[personID], statuses...)
	}
	statuses, err := g.discordStatusPreviews(ctx, accounts)
	if err != nil {
		return nil, err
	}
	ps, err := g.loadPeople(ctx, nil, []string{"whatsapp", "telegram", "slack", "discord", "line", "instagram", "signal", "messenger", "github"})
	if err != nil {
		return nil, err
	}
	if err = g.metaStories(ctx, accounts, func(_, anchor string, story InstagramStory) {
		if p := ps.byAnchor[anchor]; p != nil {
			storiesByPerson[p.ID] = append(storiesByPerson[p.ID], story.Story)
		}
	}); err != nil {
		return nil, err
	}
	for _, s := range telegram {
		if p := ps.byAnchor[storyAnchor(s.Key)]; p != nil {
			storiesByPerson[p.ID] = append(storiesByPerson[p.ID], s)
		}
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	seen, err := g.viewedStories(ctx)
	if err != nil {
		return nil, err
	}
	for id, stories := range storiesByPerson {
		p := ps.byID[id]
		if p == nil || p.self || p.hidden(hidden) {
			continue
		}
		row := StoryPerson{Person: p}
		networks := map[string]bool{}
		for _, s := range stories {
			networks[s.Network] = true
			if !s.Viewed && !seen.viewed(s.Key) && s.TS > row.UnseenTS {
				row.UnseenTS = s.TS
			}
		}
		preview, previewStatus := previewStory(stories)
		row.Preview = StoryPreview{Key: preview.Key, Kind: preview.Kind, Text: preview.Text, TS: preview.TS, Expires: preview.Expire,
			Network: preview.Network, Status: previewStatus}
		for network := range networks {
			row.Networks = append(row.Networks, network)
		}
		sort.Strings(row.Networks)
		out = append(out, row)
	}
	for id, preview := range statuses {
		p := ps.byID[id]
		if p == nil || p.self || p.hidden(hidden) || len(storiesByPerson[id]) != 0 {
			continue
		}
		out = append(out, StoryPerson{Person: p, Networks: []string{preview.Network}, Preview: preview})
	}
	out = append(out, signalGroupStoryRings(signal, seen)...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Preview.TS == out[j].Preview.TS {
			if out[i].GroupID != out[j].GroupID {
				return out[i].GroupID < out[j].GroupID
			}
			return out[i].Person.ID < out[j].Person.ID
		}
		return out[i].Preview.TS > out[j].Preview.TS
	})
	return out, nil
}

func (g *Graph) slackStatuses(ctx context.Context, accounts map[string]bool, personID int64) (map[int64][]Story, error) {
	now := g.now().UnixMilli()
	query := `SELECT pi.person_id, b.account_id, b.identity_id, b.body, b.updated_ts, b.expires_ts
		FROM most_profile_about b
		JOIN most_account a ON a.id = b.account_id AND a.network = 'slack'
		JOIN most_person_identity pi ON pi.identity_id = b.identity_id
		WHERE b.body <> '' AND b.updated_ts > ? AND b.updated_ts <= ?
			AND (b.expires_ts = 0 OR b.expires_ts > ?)
			AND EXISTS (SELECT 1 FROM most_conversation c
				JOIN most_conversation_identity ci ON ci.conversation_id = c.id
				WHERE c.account_id = b.account_id AND c.kind = 'dm' AND ci.identity_id = b.identity_id)`
	args := []any{now - storyWindow.Milliseconds(), now, now}
	if personID != 0 {
		query += " AND pi.person_id = ?"
		args = append(args, personID)
	}
	rows, err := g.main.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]Story{}
	for rows.Next() {
		s := Story{Network: "slack", Kind: "text"}
		var account string
		var identity, expires int64
		if err := rows.Scan(&s.PersonID, &account, &identity, &s.Text, &s.TS, &expires); err != nil {
			return nil, err
		}
		if accounts != nil && !accounts[account] {
			continue
		}
		s.Key = fmt.Sprintf("slack:%s:%d:%d", account, identity, s.TS)
		s.Expire = s.TS + storyWindow.Milliseconds()
		if expires > 0 {
			s.Expire = min(expires, s.Expire)
		}
		out[s.PersonID] = append(out[s.PersonID], s)
	}
	return out, rows.Err()
}

// githubStatuses are the GitHub user statuses the people pass recorded for the given accounts,
// while the GitHub people source is on. They have no provider seen receipt.
func (g *Graph) githubStatuses(ctx context.Context, accounts map[string]bool, personID int64) (map[int64][]Story, error) {
	out := map[int64][]Story{}
	if !g.SourceOn(ctx, SourceGitHub) {
		return out, nil
	}
	now := g.now().UnixMilli()
	query := `SELECT pi.person_id, b.account_id, b.identity_id, b.body, b.updated_ts, b.expires_ts
		FROM most_profile_about b
		JOIN most_account a ON a.id = b.account_id AND a.network = 'github'
		JOIN most_person_identity pi ON pi.identity_id = b.identity_id
		WHERE b.body <> '' AND b.updated_ts > ? AND b.updated_ts <= ?
			AND (b.expires_ts = 0 OR b.expires_ts > ?)`
	args := []any{now - storyWindow.Milliseconds(), now, now}
	if personID != 0 {
		query += " AND pi.person_id = ?"
		args = append(args, personID)
	}
	rows, err := g.main.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		s := Story{Network: "github", Kind: "text"}
		var account string
		var identity, expires int64
		if err := rows.Scan(&s.PersonID, &account, &identity, &s.Text, &s.TS, &expires); err != nil {
			return nil, err
		}
		if accounts != nil && !accounts[account] {
			continue
		}
		s.Key = fmt.Sprintf("gh:%s:%d:%d", account, identity, s.TS)
		s.Expire = s.TS + storyWindow.Milliseconds()
		if expires > 0 {
			s.Expire = min(expires, s.Expire)
		}
		out[s.PersonID] = append(out[s.PersonID], s)
	}
	return out, rows.Err()
}

// discordStatusPreviews reads only recent snapshots for the receiving account and previews
// them without creating stories, viewed markers or receipt paths.
func (g *Graph) discordStatusPreviews(ctx context.Context, accounts map[string]bool) (map[int64]StoryPreview, error) {
	out := make(map[int64]StoryPreview)
	now := g.now()
	rows, err := g.main.QueryContext(ctx, `
		SELECT pi.person_id, b.account_id, b.body, b.updated_ts
		FROM most_profile_about b
		JOIN most_identity i ON i.id = b.identity_id
		JOIN most_person_identity pi ON pi.identity_id = i.id
		WHERE i.network = 'discord' AND b.updated_ts > ? AND b.updated_ts <= ?
		ORDER BY b.updated_ts DESC, b.account_id, b.identity_id`,
		now.Add(-storyWindow).UnixMilli(), now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var person, updated int64
		var account, body string
		if err := rows.Scan(&person, &account, &body, &updated); err != nil {
			return nil, err
		}
		if (accounts != nil && !accounts[account]) || out[person].TS != 0 {
			continue
		}
		about := store.DiscordStatus(body, now.UnixMilli())
		if about.Text == "" {
			continue
		}
		preview := StoryPreview{Kind: "discord_status", Text: about.Text, TS: updated, Network: "discord", Status: true}
		if about.RemainingMS > 0 {
			preview.Expires = now.UnixMilli() + about.RemainingMS
			preview.AfterExpiry = store.DiscordStatus(body, preview.Expires).Text
		}
		out[person] = preview
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, g.lineStatusPreviews(ctx, accounts, out)
}

// storyIsStatus reports whether a story row is a custom status rather than a story.
func storyIsStatus(s Story) bool { return s.Network == "slack" }

// previewStory picks a person's newest story, or their newest status when they have no story
// (views.md "Pinning"), and reports whether the pick is a status.
func previewStory(stories []Story) (Story, bool) {
	var preview Story
	previewStatus := true
	for _, s := range stories {
		status := storyIsStatus(s)
		if previewStatus && !status || status == previewStatus && (s.TS > preview.TS || s.TS == preview.TS && s.Key > preview.Key) {
			preview, previewStatus = s, status
		}
	}
	return preview, previewStatus
}

// lineStatusPreviews adds LINE status messages received in the last day for people without a
// Discord status. They preview like Discord status and open the contact profile.
func (g *Graph) lineStatusPreviews(ctx context.Context, accounts map[string]bool, out map[int64]StoryPreview) error {
	now := g.now()
	rows, err := g.main.QueryContext(ctx, `
		SELECT pi.person_id, b.account_id, b.body, b.updated_ts, b.expires_ts
		FROM most_profile_about b
		JOIN most_identity i ON i.id = b.identity_id
		JOIN most_person_identity pi ON pi.identity_id = i.id
		WHERE i.network = 'line' AND b.body <> '' AND b.updated_ts > ? AND b.updated_ts <= ?
			AND (b.expires_ts = 0 OR b.expires_ts > ?)
		ORDER BY b.updated_ts DESC, b.account_id, b.identity_id`,
		now.Add(-storyWindow).UnixMilli(), now.UnixMilli(), now.UnixMilli())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var person, updated, expires int64
		var account, body string
		if err := rows.Scan(&person, &account, &body, &updated, &expires); err != nil {
			return err
		}
		if (accounts != nil && !accounts[account]) || out[person].TS != 0 {
			continue
		}
		out[person] = StoryPreview{Kind: "line_status", Text: strings.TrimSpace(body), TS: updated, Expires: expires,
			Network: "line", Status: true}
	}
	return rows.Err()
}

const telegramReadPrefix = "tg-read:"

type storySeenState struct {
	keys     map[string]bool
	telegram map[string]int
}

func (s storySeenState) viewed(key string) bool {
	return s.keys[key] || s.telegramRead(key)
}

func (s storySeenState) telegramRead(key string) bool {
	if !strings.HasPrefix(key, "tg:") {
		return false
	}
	at := strings.LastIndexByte(key, ':')
	id, _ := strconv.Atoi(key[at+1:])
	return id > 0 && id <= s.telegram[key[3:at+1]]
}

func (g *Graph) ApplyTelegramStoryRead(ctx context.Context, account string, userID int64, maxID int) (bool, error) {
	db, err := g.conn(true)
	if err != nil || !g.SourceOn(ctx, SourceTGStories) {
		return false, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	changed, err := advanceTelegramStoryRead(ctx, tx, account, userID, maxID, g.now().UnixMilli())
	if err != nil {
		return false, err
	}
	return changed, tx.Commit()
}

// Store one expiring watermark per account and author, including when the read
// arrives before the story. The bounded poll refreshes it for active stories.
func advanceTelegramStoryRead(ctx context.Context, tx *sql.Tx, account string, userID int64, maxID int, now int64) (bool, error) {
	prefix := fmt.Sprintf("%s%s:%d:", telegramReadPrefix, account, userID)
	var current int
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(CAST(substr(key, length(?) + 1) AS INTEGER)), 0)
		FROM g_story_viewed WHERE substr(key, 1, length(?)) = ? AND expires_ts > ?`, prefix, prefix, prefix, now).Scan(&current)
	if err != nil || current >= maxID {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM g_story_viewed WHERE substr(key, 1, length(?)) = ? OR expires_ts <= ?`, prefix, prefix, now); err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO g_story_viewed (key, expires_ts) VALUES (?, ?)`,
		prefix+strconv.Itoa(maxID), now+(7*storyWindow).Milliseconds())
	return current < maxID, err
}

func (g *Graph) viewedStories(ctx context.Context) (storySeenState, error) {
	db, err := g.conn(true)
	if err != nil {
		return storySeenState{}, err
	}
	rows, err := db.QueryContext(ctx, `SELECT key FROM g_story_viewed WHERE expires_ts > ?`, g.now().UnixMilli())
	if err != nil {
		return storySeenState{}, err
	}
	defer rows.Close()
	seen := storySeenState{keys: map[string]bool{}, telegram: map[string]int{}}
	for rows.Next() {
		var key string
		if err = rows.Scan(&key); err != nil {
			return storySeenState{}, err
		}
		if strings.HasPrefix(key, telegramReadPrefix) {
			raw := strings.TrimPrefix(key, telegramReadPrefix)
			at := strings.LastIndexByte(raw, ':')
			if at >= 0 {
				id, _ := strconv.Atoi(raw[at+1:])
				seen.telegram[raw[:at+1]] = max(seen.telegram[raw[:at+1]], id)
			}
		} else {
			seen.keys[key] = true
		}
	}
	return seen, rows.Err()
}

// ViewStory records no read receipt. It accepts only an active story of this canonical person.
func (g *Graph) ViewStory(ctx context.Context, personID int64, key string) (bool, error) {
	return g.ViewStoryInAccounts(ctx, personID, key, nil)
}

func (g *Graph) ViewStoryInAccounts(ctx context.Context, personID int64, key string, accounts map[string]bool) (bool, error) {
	stories, err := g.PersonStoriesInAccounts(ctx, personID, accounts)
	if err != nil {
		return false, err
	}
	for _, s := range stories {
		if s.Key != key || s.Viewed {
			continue
		}
		return g.recordStoryMarker(ctx, s.Key, s.Expire)
	}
	return false, nil
}

// ClaimStoryReceipt reserves an outgoing receipt for a verified target before its network write.
// A separate key in the expiring marker store keeps a local view independent of dispatch.
func (g *Graph) ClaimStoryReceipt(ctx context.Context, key string, target *SeenTarget) (bool, error) {
	if target == nil || target.Stub || target.Expires <= g.now().UnixMilli() {
		return false, nil
	}
	return g.recordStoryMarker(ctx, storyReceiptKeyPrefix+key, target.Expires)
}

func (g *Graph) recordStoryMarker(ctx context.Context, key string, expires int64) (bool, error) {
	db, err := g.conn(true)
	if err != nil {
		return false, err
	}
	if _, err = db.ExecContext(ctx, `DELETE FROM g_story_viewed WHERE expires_ts <= ?`, g.now().UnixMilli()); err != nil {
		return false, err
	}
	r, err := db.ExecContext(ctx, `INSERT INTO g_story_viewed (key, expires_ts) VALUES (?, ?) ON CONFLICT DO NOTHING`, key, expires)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// whatsAppStatuses reads the status chat's items of the last 24 hours, per poster's person (only
// these persons when personIDs is set).
func (g *Graph) whatsAppStatuses(ctx context.Context, personIDs []int64, accounts map[string]bool) (map[int64][]Story, error) {
	since := g.now().Add(-storyWindow).UnixMilli()
	q := `SELECT it.native_id, it.ts, COALESCE(json_extract(e.payload, '$."m.new_content"'), it.payload),
			COALESCE(e.summary, it.summary), COALESCE(e.blob_ref, it.blob_ref), pi.person_id, a.id
		FROM most_conversation c JOIN most_account a ON a.id = c.account_id AND a.network = 'whatsapp'
		JOIN most_item it ON it.conversation_id = c.id
		JOIN most_identity i ON i.id = it.sender_identity_id AND i.network = a.network
		JOIN most_person_identity pi ON pi.identity_id = i.id
		LEFT JOIN most_item e ON e.id = (SELECT u.id FROM most_item u WHERE u.conversation_id = c.id
			AND u.relates_to = it.native_id AND u.relation_type = 'edit' AND u.sender_identity_id = it.sender_identity_id
			AND json_valid(u.payload) ORDER BY u.ts DESC, u.id DESC LIMIT 1)
		WHERE c.kind = 'story_feed' AND it.kind = 'story' AND it.relation_type = '' AND it.from_me = 0
			AND it.ts > ? AND it.ts <= ?
			AND NOT EXISTS (SELECT 1 FROM most_item d WHERE d.conversation_id = c.id
				AND d.relates_to = it.native_id AND d.relation_type = 'redaction')`
	args := []any{since, g.now().UnixMilli()}
	if personIDs != nil {
		q += ` AND pi.person_id IN (` + placeholders(len(personIDs)) + `)`
		for _, id := range personIDs {
			args = append(args, id)
		}
	}
	rows, err := g.main.QueryContext(ctx, q+` ORDER BY it.ts`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]Story{}
	for rows.Next() {
		var native, payload, summary, blob, account string
		var ts, pid int64
		if err = rows.Scan(&native, &ts, &payload, &summary, &blob, &pid, &account); err != nil {
			return nil, err
		}
		if accounts != nil && !accounts[account] {
			continue
		}
		var c struct {
			MsgType string `json:"msgtype"`
			Body    string `json:"body"`
			Name    string `json:"filename"`
			Info    struct {
				Mime string `json:"mimetype"`
			} `json:"info"`
		}
		_ = json.Unmarshal([]byte(payload), &c)
		s := Story{Key: "wa:" + native, PersonID: pid, Network: "whatsapp", TS: ts, Expire: ts + storyWindow.Milliseconds(),
			Kind: "text", Text: c.Body, CanMarkSeen: true}
		switch c.MsgType {
		case "m.image":
			s.Kind, s.BlobRef, s.Mime = "image", blob, c.Info.Mime
		case "m.video":
			s.Kind, s.BlobRef, s.Mime = "video", blob, c.Info.Mime
		case "m.text":
		default:
			continue // audio, files, stickers: not statuses to play
		}
		if s.Kind != "text" && (s.Text == c.Name || (c.Name == "" && (strings.HasPrefix(s.Text, "IMG-") ||
			strings.HasPrefix(s.Text, "VID-")))) {
			s.Text = "" // the body of a media message is its file name
		}
		if s.Kind == "text" && s.Text == "" {
			s.Text = summary
		}
		out[pid] = append(out[pid], s)
	}
	return out, rows.Err()
}

// storyAnchor is the identity of a Telegram story key "tg:<account>:<user>:<story>".
func storyAnchor(key string) string {
	parts := strings.Split(key, ":")
	if len(parts) < 4 {
		return ""
	}
	return "telegram/" + parts[len(parts)-2]
}

// telegramStories are the unexpired Telegram stories of some identities (all when nil).
func (g *Graph) telegramStories(ctx context.Context, anchors []string, accounts map[string]bool) ([]Story, error) {
	db, err := g.conn(true)
	if err != nil {
		return nil, nil
	}
	q := `SELECT o.source_ref, o.raw, o.account_id FROM g_observation o
		JOIN g_claim_evidence ev ON ev.observation_id = o.id JOIN g_claim c ON c.id = ev.claim_id AND c.status = 'active'
		JOIN g_entity e ON e.id = c.subject WHERE o.source = ?`
	args := []any{SourceTGStories}
	if anchors != nil {
		if len(anchors) == 0 {
			return nil, nil
		}
		q += ` AND e.key IN (` + placeholders(len(anchors)) + `)`
		for _, a := range anchors {
			args = append(args, a)
		}
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nowMS := g.now().UnixMilli()
	var out []Story
	for rows.Next() {
		var ref, raw, account string
		if err = rows.Scan(&ref, &raw, &account); err != nil {
			return nil, err
		}
		if accounts != nil && !accounts[account] {
			continue
		}
		var r struct {
			Date    int64  `json:"date"`
			Expire  int64  `json:"expire"`
			Caption string `json:"caption"`
			Mime    string `json:"mime"`
			Blob    string `json:"blob"`
			Stub    bool   `json:"stub"`
		}
		_ = json.Unmarshal([]byte(raw), &r)
		if r.Expire <= 0 {
			r.Expire = r.Date + storyWindow.Milliseconds()
		}
		if r.Expire <= nowMS || r.Date > nowMS {
			continue
		}
		s := Story{Key: ref, Network: "telegram", TS: r.Date, Expire: r.Expire, Text: r.Caption, BlobRef: r.Blob, Mime: r.Mime,
			Kind: "image", CanMarkSeen: !r.Stub, Stub: r.Stub}
		if strings.HasPrefix(r.Mime, "video/") {
			s.Kind = "video"
		}
		if r.Blob == "" {
			s.Kind = "text"
			if s.Text == "" {
				s.Text = "A story (its media could not be loaded)"
			}
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SeenTarget is what the API needs to send one seen receipt.
type SeenTarget struct {
	InstagramOwner  string
	InstagramReel   string
	InstagramTaken  int64
	SignalAuthor    string
	SignalTimestamp int64
	SignalGroupID   int64
	Network         string
	// ItemNativeID is a WhatsApp status's item.
	ItemNativeID      string
	MessengerBucketID string
	MessengerStoryID  string
	// AccountID, UserID, AccessHash and StoryID address a Telegram story.
	AccountID  string
	UserID     int64
	AccessHash int64
	StoryID    int
	Stub       bool
	Expires    int64
}

// SeenTargetOf resolves a story key for Mark seen.
func (g *Graph) SeenTargetOf(ctx context.Context, key string) (*SeenTarget, error) {
	return g.SeenTargetInAccounts(ctx, key, nil)
}

func (g *Graph) SeenTargetInAccounts(ctx context.Context, key string, accounts map[string]bool) (*SeenTarget, error) {
	if g.State() != StateOn {
		return nil, errUnknown("story", "")
	}
	if strings.HasPrefix(key, "fb:") {
		return g.messengerStorySeenTarget(ctx, key, accounts)
	}
	if strings.HasPrefix(key, "ig:") {
		return g.instagramSeenTarget(ctx, key, accounts)
	}
	if strings.HasPrefix(key, "sg:") {
		return g.signalSeenTarget(ctx, key, accounts)
	}
	if native, ok := strings.CutPrefix(key, "wa:"); ok {
		if !g.SourceOn(ctx, SourceStatus) {
			return nil, errUnknown("story", "")
		}
		var personID int64
		var accountID string
		if err := g.main.QueryRowContext(ctx, `SELECT pi.person_id, c.account_id FROM most_item it
			JOIN most_person_identity pi ON pi.identity_id = it.sender_identity_id
			JOIN most_conversation c ON c.id = it.conversation_id
			WHERE it.native_id = ? AND it.kind = 'story' AND c.kind = 'story_feed' AND it.from_me = 0
				AND it.relation_type = '' AND it.account_id = c.account_id`, native).Scan(&personID, &accountID); err != nil {
			return nil, errUnknown("story", "")
		}
		stories, err := g.PersonStoriesInAccounts(ctx, personID, accounts)
		if err != nil {
			return nil, err
		}
		for _, story := range stories {
			if story.Key == key {
				return &SeenTarget{Network: "whatsapp", ItemNativeID: native, AccountID: accountID, Expires: story.Expire}, nil
			}
		}
		return nil, errUnknown("story", "")
	}
	if !strings.HasPrefix(key, "tg:") || !g.SourceOn(ctx, SourceTGStories) {
		return nil, errUnknown("story", "")
	}
	db, err := g.conn(true)
	if err != nil {
		return nil, err
	}
	var raw string
	if err = db.QueryRowContext(ctx, `SELECT raw FROM g_observation WHERE source = ? AND source_ref = ?`, SourceTGStories, key).Scan(&raw); err != nil {
		return nil, errUnknown("story", key)
	}
	var r struct {
		StoryID    int    `json:"story_id"`
		AccessHash string `json:"access_hash"`
		Account    string `json:"account"`
		UserID     string `json:"user_id"`
		Date       int64  `json:"date"`
		Expire     int64  `json:"expire"`
		Stub       bool   `json:"stub"`
	}
	_ = json.Unmarshal([]byte(raw), &r)
	if r.Expire <= 0 {
		r.Expire = r.Date + storyWindow.Milliseconds()
	}
	if r.Expire <= g.now().UnixMilli() || (accounts != nil && !accounts[r.Account]) {
		return nil, errUnknown("story", "")
	}
	t := &SeenTarget{Network: "telegram", AccountID: r.Account, StoryID: r.StoryID, Stub: r.Stub, Expires: r.Expire}
	_, _ = fmt.Sscan(r.AccessHash, &t.AccessHash)
	_, _ = fmt.Sscan(r.UserID, &t.UserID)
	return t, nil
}
