package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// KindStoryFeed is a private bridge portal that supplies ephemeral stories, with no chat thread.
const KindStoryFeed = "story_feed"

// KindStory is a source story or a relation to one in that private portal.
const KindStory = "story"

func (s *Store) StoryFeedIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM most_conversation WHERE kind = 'story_feed'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// RecordProfileAbout accepts an update only for a known identity and its receiving account. Empty
// bodies retain the source timestamp, so an older update cannot resurrect the cleared About.
func (s *Store) RecordProfileAbout(ctx context.Context, accountID, network string, nativeIDs []string, body string, ts, expiresMS int64) (bool, error) {
	if len(nativeIDs) == 0 || ts <= 0 {
		return false, nil
	}
	body = strings.TrimSpace(body)
	args := []any{accountID, body, ts, expiresMS, network, accountID}
	for _, nativeID := range nativeIDs {
		args = append(args, nativeID)
	}
	guard := ""
	update := `excluded.updated_ts > most_profile_about.updated_ts`
	if network == "slack" {
		guard = ` AND EXISTS (SELECT 1 FROM most_conversation c
			JOIN most_conversation_identity ci ON ci.conversation_id = c.id
			WHERE c.account_id = ? AND c.kind = 'dm' AND ci.identity_id = i.id)`
		args = append(args, accountID)
	}
	if network == "github" {
		// The people pass reads every participant's profile: an empty status clears a stored one
		// but never adds an empty row (github.md "Profiles and pictures").
		guard = ` AND (? <> '' OR EXISTS (SELECT 1 FROM most_profile_about b WHERE b.account_id = ? AND b.identity_id = i.id AND b.body <> ''))`
		args = append(args, body, accountID)
	}
	if network == "discord" {
		update = `excluded.updated_ts >= most_profile_about.updated_ts AND excluded.body <> most_profile_about.body`
	}
	if network == "matrix" {
		// A presence stream can include group participants. Only keep text for an exact direct
		// chat of the receiving account. Repeated presence notices do not update its timestamp.
		guard = ` AND EXISTS (SELECT 1 FROM most_conversation c
			JOIN most_conversation_identity ci ON ci.conversation_id = c.id
			WHERE c.account_id = ? AND c.kind = 'dm' AND ci.identity_id = i.id)
			AND (? <> '' OR EXISTS (SELECT 1 FROM most_profile_about b WHERE b.account_id = ? AND b.identity_id = i.id))`
		args = append(args, accountID, body, accountID)
		update = `excluded.updated_ts >= most_profile_about.updated_ts AND excluded.body <> most_profile_about.body`
	}
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_profile_about (account_id, identity_id, body, updated_ts, expires_ts)
		SELECT ?, i.id, ?, ?, ? FROM most_identity i
		WHERE i.network = ? AND EXISTS (SELECT 1 FROM most_account a WHERE a.id = ? AND a.network = i.network)
			AND i.native_id IN (`+placeholders(len(nativeIDs))+`)`+guard+`
		ON CONFLICT (account_id, identity_id) DO UPDATE SET body = excluded.body, updated_ts = excluded.updated_ts, expires_ts = excluded.expires_ts
		WHERE `+update, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

type ProfileAboutValue struct {
	Text        string `json:"text"`
	RemainingMS int64  `json:"remaining_ms,omitempty"`
}

const whatsappAboutFreshness = 24 * time.Hour

// ClearDiscordPresence drops snapshots from an earlier process. A linked gateway
// session seeds new snapshots when it delivers READY.
func (s *Store) ClearDiscordPresence(ctx context.Context) error {
	var exists bool
	if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM most_profile_about b JOIN most_account a ON a.id = b.account_id
		WHERE a.network = 'discord')`).Scan(&exists); err != nil || !exists {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM most_profile_about
		WHERE account_id IN (SELECT id FROM most_account WHERE network = 'discord')`)
	return err
}

// ProfileAbout returns a provider field already received on this device. For an exact chat only the
// receiving account and a verified one-to-one participant qualify. A merged person uses its
// current WhatsApp About first, then Matrix status from a remaining direct chat, then LINE status.
// A Discord friend snapshot can appear alongside that profile text.
func (s *Store) ProfileAbout(ctx context.Context, personID, conversationID, nowMS int64) (ProfileAboutValue, error) {
	return s.ProfileAboutInAccounts(ctx, personID, conversationID, nowMS, nil)
}

func (s *Store) ProfileAboutInAccounts(ctx context.Context, personID, conversationID, nowMS int64, accounts map[string]bool) (ProfileAboutValue, error) {
	if conversationID > 0 || personID <= 0 {
		return s.profileAboutFor(ctx, personID, conversationID, nowMS, accounts, "")
	}
	about, err := s.profileAboutFor(ctx, personID, 0, nowMS, accounts, "whatsapp")
	if err == nil && about.Text == "" {
		about, err = s.profileAboutFor(ctx, personID, 0, nowMS, accounts, "matrix")
	}
	if err != nil {
		return about, err
	}
	if about.Text == "" {
		about, err = s.profileAboutFor(ctx, personID, 0, nowMS, accounts, "line")
		if err != nil {
			return about, err
		}
	}
	discord, err := s.profileAboutFor(ctx, personID, 0, nowMS, accounts, "discord")
	if err != nil {
		return about, err
	}
	about = joinProfileAbout(about, discord)
	// A current email out-of-office status leads (email.md "Auto-replies and out of office").
	away, err := s.profileAboutFor(ctx, personID, 0, nowMS, accounts, emailAboutNetworks)
	if err != nil {
		return about, err
	}
	return joinProfileAbout(away, about), nil
}

// emailAboutNetworks selects the email networks, whose About is an out-of-office status.
const emailAboutNetworks = "email"

func joinProfileAbout(first, second ProfileAboutValue) ProfileAboutValue {
	if second.Text == "" {
		return first
	}
	if first.Text == "" {
		return second
	}
	first.Text += " · " + second.Text
	if second.RemainingMS > 0 && (first.RemainingMS == 0 || second.RemainingMS < first.RemainingMS) {
		first.RemainingMS = second.RemainingMS
	}
	return first
}

func (s *Store) profileAboutFor(ctx context.Context, personID, conversationID, nowMS int64, accounts map[string]bool, personNetwork string) (ProfileAboutValue, error) {
	var where string
	var args []any
	switch {
	case conversationID > 0:
		where = `EXISTS (SELECT 1 FROM most_conversation c
			JOIN most_conversation_identity ci ON ci.conversation_id = c.id
			WHERE c.id = ? AND c.kind = 'dm' AND ci.identity_id = b.identity_id AND c.account_id = b.account_id)`
		args = []any{conversationID}
	case personID > 0:
		where = `i.network = ? AND EXISTS (SELECT 1 FROM most_person_identity pi WHERE pi.person_id = ? AND pi.identity_id = b.identity_id)`
		args = []any{personNetwork, personID}
		if personNetwork == emailAboutNetworks {
			// Any of the person's addresses on any email account. A newer status that has
			// already lapsed must not hide an older one still current.
			where = `i.network IN ('gmail', 'outlook', 'imap', 'pop3') AND b.body <> '' AND b.expires_ts > ?
				AND EXISTS (SELECT 1 FROM most_person_identity pi WHERE pi.person_id = ? AND pi.identity_id = b.identity_id)`
			args = []any{nowMS, personID}
		}
		if personNetwork == "discord" {
			where += ` AND b.body <> ''`
		}
		if personNetwork == "matrix" {
			where += ` AND EXISTS (SELECT 1 FROM most_conversation c
				JOIN most_conversation_identity ci ON ci.conversation_id = c.id
				WHERE c.account_id = b.account_id AND c.kind = 'dm' AND ci.identity_id = b.identity_id)`
		}
	default:
		return ProfileAboutValue{}, nil
	}
	if accounts != nil {
		start := len(args)
		for account, allowed := range accounts {
			if allowed {
				args = append(args, account)
			}
		}
		if len(args) == start {
			return ProfileAboutValue{}, nil
		}
		where += ` AND b.account_id IN (` + placeholders(len(args)-start) + `)`
	}
	var value ProfileAboutValue
	var network string
	var updatedMS, expiresMS int64
	err := s.DB.QueryRowContext(ctx, `SELECT b.body, i.network, b.updated_ts, b.expires_ts FROM most_profile_about b
  JOIN most_identity i ON i.id = b.identity_id WHERE `+where+
		` ORDER BY b.updated_ts DESC, b.account_id, b.identity_id LIMIT 1`, args...).Scan(&value.Text, &network, &updatedMS, &expiresMS)
	if errors.Is(err, sql.ErrNoRows) {
		return ProfileAboutValue{}, nil
	}
	if err != nil {
		return ProfileAboutValue{}, err
	}
	if updatedMS > nowMS {
		return ProfileAboutValue{}, nil
	}
	if network == "discord" {
		return DiscordPresenceAbout(value.Text, nowMS), nil
	}
	if network == "whatsapp" {
		expiresMS = updatedMS + whatsappAboutFreshness.Milliseconds()
	}
	if expiresMS > 0 && value.Text != "" {
		if expiresMS <= nowMS {
			return ProfileAboutValue{}, nil
		}
		value.RemainingMS = expiresMS - nowMS
	}
	return value, nil
}

// DiscordStatus is the snapshot's custom status and activity without its presence, for the
// hub strip's status tier. Online, idle, do not disturb and offline are presence, not status.
func DiscordStatus(body string, nowMS int64) ProfileAboutValue {
	var snapshot map[string]any
	if json.Unmarshal([]byte(body), &snapshot) != nil {
		return ProfileAboutValue{}
	}
	delete(snapshot, "presence")
	stripped, err := json.Marshal(snapshot)
	if err != nil {
		return ProfileAboutValue{}
	}
	return DiscordPresenceAbout(string(stripped), nowMS)
}

// DiscordPresenceAbout renders the Discord snapshot with the custom status's own expiry.
// Removing custom text leaves the independently reported presence and activity available.
func DiscordPresenceAbout(body string, nowMS int64) ProfileAboutValue {
	var snapshot struct {
		Custom   string
		Expires  time.Time
		Presence string
		Activity string
	}
	if json.Unmarshal([]byte(body), &snapshot) != nil {
		return ProfileAboutValue{}
	}
	var out ProfileAboutValue
	if !snapshot.Expires.IsZero() && snapshot.Custom != "" {
		out.RemainingMS = snapshot.Expires.UnixMilli() - nowMS
		if out.RemainingMS <= 0 {
			snapshot.Custom, out.RemainingMS = "", 0
		}
	}
	var parts []string
	for _, part := range []string{snapshot.Custom, snapshot.Presence, snapshot.Activity} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	out.Text = strings.Join(parts, " · ")
	return out
}
