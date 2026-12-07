package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// Chosen photos (data-model.md "Chosen photo"): a preference in most_pref, key "photo", scope
// "person:<network>/<native_id>" of one of a person's identities, or "conv:<native_id>" of one of a
// group thread's conversations. No value means Automatic.

const photoKey = "photo"

// PhotoChoice selects a source picture, a local photo, or a generated avatar.
type PhotoChoice struct {
	// Identity is "<network>/<native_id>" of one of the person's identities.
	Identity string `json:"identity,omitempty"`
	// Conversation is the native ID of one of a group thread's conversations.
	Conversation string `json:"conversation,omitempty"`
	// Blob is the mxc URI of the user's own photo in the local blob store.
	Blob string `json:"blob,omitempty"`
	// Logo pins a person's sender logo or initials: "bimi", "favicon" or "initials" (sender-logos.md).
	Logo string `json:"logo,omitempty"`
	// Members selects a collage of the group’s current members.
	Members bool `json:"members,omitempty"`
}

// PhotoPref is a stored choice with the time it was made.
type PhotoPref struct {
	Choice    PhotoChoice
	UpdatedTS int64
}

func (c *PhotoChoice) empty() bool {
	return c == nil || c.Identity == "" && c.Conversation == "" && c.Blob == "" && c.Logo == "" && !c.Members
}

// PhotoChoices returns every stored photo choice by scope.
func (s *Store) PhotoChoices(ctx context.Context) (map[string]PhotoPref, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT scope, value, updated_ts FROM most_pref WHERE key = ? AND value <> ''`, photoKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]PhotoPref{}
	for rows.Next() {
		var scope, raw string
		var ts int64
		if err = rows.Scan(&scope, &raw, &ts); err != nil {
			return nil, err
		}
		var c PhotoChoice
		if json.Unmarshal([]byte(raw), &c) == nil && !c.empty() {
			out[scope] = PhotoPref{Choice: c, UpdatedTS: ts}
		}
	}
	return out, rows.Err()
}

// latestPhoto returns the most recently made choice among scopes, or nil.
func (s *Store) latestPhoto(ctx context.Context, scopes []string) (*PhotoChoice, error) {
	if len(scopes) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(scopes)+1)
	for _, sc := range scopes {
		args = append(args, sc)
	}
	args = append(args, photoKey)
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM most_pref WHERE scope IN (`+placeholders(len(scopes))+`) AND key = ?
		AND value <> '' ORDER BY updated_ts DESC LIMIT 1`, args...).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var c PhotoChoice
	if json.Unmarshal([]byte(raw), &c) != nil || c.empty() {
		return nil, nil
	}
	return &c, nil
}

// setPhoto clears the choice on every scope and stores ch on the first; nil means Automatic.
func (s *Store) setPhoto(ctx context.Context, scopes []string, ch *PhotoChoice) error {
	if len(scopes) == 0 {
		return errors.New("nothing to set a photo on")
	}
	for _, sc := range scopes {
		if err := s.SetPref(ctx, sc, photoKey, ""); err != nil {
			return err
		}
	}
	if ch.empty() {
		return nil
	}
	raw, err := json.Marshal(ch)
	if err != nil {
		return err
	}
	return s.SetPref(ctx, scopes[0], photoKey, string(raw))
}

// PersonPhoto returns a person's chosen photo, or nil for Automatic.
func (s *Store) PersonPhoto(ctx context.Context, personID int64) (*PhotoChoice, error) {
	scopes, err := s.personScopes(ctx, personID)
	if err != nil {
		return nil, err
	}
	return s.latestPhoto(ctx, scopes)
}

// SetPersonPhoto sets a person's chosen photo, or restores Automatic when ch is nil. An identity
// choice must name one of the person's identities.
func (s *Store) SetPersonPhoto(ctx context.Context, personID int64, ch *PhotoChoice) error {
	scopes, err := s.personScopes(ctx, personID)
	if err != nil {
		return err
	}
	if len(scopes) == 0 {
		return errors.New("no such person")
	}
	if ch != nil && ch.Identity != "" {
		found := false
		for _, sc := range scopes {
			if sc == "person:"+ch.Identity {
				found = true
			}
		}
		if !found {
			return errors.New("that picture is not one of this person's")
		}
	}
	if ch != nil {
		ch.Conversation, ch.Members = "", false
	}
	return s.setPhoto(ctx, scopes, ch)
}

func groupScopes(natives []string) []string {
	out := make([]string, 0, len(natives))
	for _, n := range natives {
		out = append(out, "conv:"+n)
	}
	return out
}

// GroupPhoto returns a group thread's chosen photo from its conversations' native IDs, or nil.
func (s *Store) GroupPhoto(ctx context.Context, natives []string) (*PhotoChoice, error) {
	return s.latestPhoto(ctx, groupScopes(natives))
}

// SetGroupPhoto sets a group thread's chosen photo, or restores Automatic when ch is nil.
func (s *Store) SetGroupPhoto(ctx context.Context, natives []string, ch *PhotoChoice) error {
	if ch != nil && ch.Conversation != "" {
		found := false
		for _, n := range natives {
			if n == ch.Conversation {
				found = true
			}
		}
		if !found {
			return errors.New("that picture is not one of this group's")
		}
	}
	if ch != nil {
		ch.Identity, ch.Logo = "", ""
	}
	return s.setPhoto(ctx, groupScopes(natives), ch)
}

// GroupAvatar returns the group's usable picture, or an empty string for a member collage.
func GroupAvatar(ch *PhotoChoice, convs []*Conversation, auto string) string {
	if ch != nil {
		if ch.Members {
			return ""
		}
		if ch.Blob != "" {
			return ch.Blob
		}
		for _, c := range convs {
			if ch.Conversation != "" && c.NativeID == ch.Conversation && c.Avatar != "" {
				return c.Avatar
			}
		}
	}
	if auto != "" {
		return auto
	}
	for _, c := range convs {
		if c.Kind == "group" && c.Avatar != "" {
			return c.Avatar
		}
	}
	return ""
}

// PersonAvatarOfIdentity returns the picture of the person an identity belongs to ("" when none),
// so notifications show the chosen photo too.
func (s *Store) PersonAvatarOfIdentity(ctx context.Context, identityID int64) (string, error) {
	var avatar string
	err := s.DB.QueryRowContext(ctx, `SELECT p.avatar FROM most_person_identity pi JOIN most_person p ON p.id = pi.person_id
		WHERE pi.identity_id = ? AND p.avatar <> '' LIMIT 1`, identityID).Scan(&avatar)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return avatar, err
}

// PhotoIdentity splits an identity choice into network and native ID.
func PhotoIdentity(ref string) (network, nativeID string, ok bool) {
	network, nativeID, ok = strings.Cut(ref, "/")
	return network, nativeID, ok && network != "" && nativeID != ""
}

// ChatPicture is a conversation's picture as the hub shows it: the photo the user chose for the
// chat, else its own picture (a tracking chat's product pictures or store logo), else, for an email
// thread, its newest sender's picture (views.md "Hub rows").
func (s *Store) ChatPicture(ctx context.Context, c *Conversation) string {
	if c == nil {
		return ""
	}
	photos, err := s.PhotoChoices(ctx)
	if err != nil {
		return c.Avatar
	}
	if pp, ok := photos["conv:"+c.NativeID]; ok {
		return GroupAvatar(&pp.Choice, []*Conversation{c}, c.Avatar)
	}
	if c.Avatar == "" && c.Kind == "email_thread" {
		if pics, err := s.emailSenderPictures(ctx, c.ID); err == nil {
			return pics[c.ID]
		}
	}
	return c.Avatar
}

// emailSenderPictures returns, for email threads without their own picture, the picture of the
// sender of their newest message not from the user: the sender's person's picture (a chosen photo,
// a contact or network photo, or a sender logo), else the identity's. With conversationID 0 it
// covers every such thread, else that one. Threads whose sender has no picture are absent.
func (s *Store) emailSenderPictures(ctx context.Context, conversationID int64) (map[int64]string, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT c.id, COALESCE(NULLIF(p.avatar, ''), i.avatar, '') FROM most_conversation c
		JOIN most_item it ON it.id = (SELECT x.id FROM most_item x WHERE x.conversation_id = c.id
			AND x.from_me = 0 AND x.sender_identity_id IS NOT NULL ORDER BY x.ts DESC, x.id DESC LIMIT 1)
		JOIN most_identity i ON i.id = it.sender_identity_id
		LEFT JOIN most_person_identity pi ON pi.identity_id = i.id
		LEFT JOIN most_person p ON p.id = pi.person_id
		WHERE c.kind = 'email_thread' AND c.avatar = '' AND (? = 0 OR c.id = ?)`, conversationID, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var avatar string
		if err = rows.Scan(&id, &avatar); err != nil {
			return nil, err
		}
		if avatar != "" {
			out[id] = avatar
		}
	}
	return out, rows.Err()
}
