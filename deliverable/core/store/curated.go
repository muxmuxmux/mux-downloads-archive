package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf16"
)

// User-curated state keyed by stable thread keys (data-model.md "Drafts", "Archive, reminders and
// labels"): drafts, the user's archive and reminders. The keys are the pin keys, so a key names the
// same thread on every device and follows a person through merges and splits.

// ThreadKeyFor returns the stable key a new row for a thread gets (see pinKeyFor).
func (s *Store) ThreadKeyFor(ctx context.Context, threadID string) (string, error) {
	return s.pinKeyFor(ctx, threadID)
}

// ConversationKey is the stable key of one conversation: its channel view's draft key, and the
// thread key of a group or standalone thread.
func (s *Store) ConversationKey(ctx context.Context, convID int64) (string, error) {
	var nativeID string
	err := s.DB.QueryRowContext(ctx, `SELECT native_id FROM most_conversation WHERE id = ?`, convID).Scan(&nativeID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("no such conversation")
	}
	return "conv:" + nativeID, err
}

// keyResolver resolves thread keys to local thread IDs, caching within one read.
type keyResolver struct {
	s     *Store
	cache map[string]string
}

func (s *Store) resolver() *keyResolver { return &keyResolver{s: s, cache: map[string]string{}} }

func (r *keyResolver) resolve(ctx context.Context, key string) (string, error) {
	if tid, ok := r.cache[key]; ok {
		return tid, nil
	}
	tid, err := r.s.ResolvePinKey(ctx, key)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(tid, "c:") {
		// A member of a merged group belongs to the group's thread, named by its anchor.
		_, id, _ := ParseThreadID(tid)
		var group sql.NullInt64
		if err = r.s.queryer().QueryRowContext(ctx, `SELECT thread_group_id FROM most_conversation WHERE id = ? AND thread_kind = 'group'`, id).Scan(&group); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if group.Valid {
			tid = ConversationThreadID(group.Int64)
		}
	}
	r.cache[key] = tid
	return tid, nil
}

// keysOf returns the keys of a table's rows that currently name the thread. Only "person:" keys are
// considered when personOnly is set.
func (s *Store) keysOf(ctx context.Context, table, threadID string, personOnly bool) ([]string, error) {
	q := `SELECT thread_key FROM ` + table
	if personOnly {
		q += ` WHERE thread_key LIKE 'person:%'`
	}
	rows, err := s.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err = rows.Scan(&k); err != nil {
			rows.Close()
			return nil, err
		}
		keys = append(keys, k)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	r := s.resolver()
	var out []string
	for _, k := range keys {
		tid, err := r.resolve(ctx, k)
		if err != nil {
			return nil, err
		}
		if tid == threadID {
			out = append(out, k)
		}
	}
	return out, nil
}

// keyForThread returns the key of the table's existing row for the thread, or a new key.
func (s *Store) keyForThread(ctx context.Context, table, threadID string) (string, error) {
	keys, err := s.keysOf(ctx, table, threadID, false)
	if err != nil {
		return "", err
	}
	if len(keys) > 0 {
		return keys[0], nil
	}
	return s.ThreadKeyFor(ctx, threadID)
}

// ---- drafts ----

// DraftKey returns the key of a composer's draft: a conversation's (the channel view), or a
// thread's (the person view, a merged group). A person thread keeps the key of its existing draft.
func (s *Store) DraftKey(ctx context.Context, threadID string, convID int64) (string, error) {
	if convID != 0 {
		return s.ConversationKey(ctx, convID)
	}
	kind, id, err := ParseThreadID(threadID)
	if err != nil {
		return "", err
	}
	if kind == 'c' {
		return s.ConversationKey(ctx, id)
	}
	keys, err := s.keysOf(ctx, "most_draft", threadID, true)
	if err != nil {
		return "", err
	}
	if len(keys) > 0 {
		return keys[0], nil
	}
	return s.ThreadKeyFor(ctx, threadID)
}

// Draft returns the draft text under a key ("" when none).
func (s *Store) Draft(ctx context.Context, key string) (string, error) {
	var text string
	err := s.DB.QueryRowContext(ctx, `SELECT text FROM most_draft WHERE thread_key = ?`, key).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return text, err
}

// DraftMentionSpan uses UTF-16 offsets into the plain draft text.
type DraftMentionSpan struct {
	ID    string `json:"id"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

type DraftMentionContext struct {
	ConversationID int64              `json:"conversation_id"`
	ProfileID      string             `json:"profile_id"`
	Mentions       []DraftMentionSpan `json:"mentions"`
}

func (m *DraftMentionContext) validFor(text string) bool {
	if m.ConversationID <= 0 || len(m.ProfileID) > 256 || len(m.Mentions) == 0 || len(m.Mentions) > 32 {
		return false
	}
	units := utf16.Encode([]rune(text))
	end := 0
	for _, mention := range m.Mentions {
		if mention.ID == "" || len(mention.ID) > 1024 || mention.Start < end || mention.Start >= len(units) ||
			mention.End <= mention.Start+1 || mention.End > len(units) || mention.End-mention.Start > 512 ||
			units[mention.Start] != '@' || mention.End < len(units) && units[mention.End] >= 0xdc00 && units[mention.End] <= 0xdfff {
			return false
		}
		end = mention.End
	}
	return true
}

// ComposerDraft is the text plus local, chat-scoped mention ranges. Portable drafts use plain text.
type ComposerDraft struct {
	Text           string               `json:"text"`
	MentionContext *DraftMentionContext `json:"mention_context,omitempty"`
}

func (d ComposerDraft) Validate() error {
	if d.MentionContext != nil && !d.MentionContext.validFor(d.Text) {
		return errors.New("invalid draft mentions")
	}
	return nil
}

const draftMentionScope = "draft:"
const draftMentionKey = "chat_mentions_v1"

type draftMentionMetadata struct {
	Digest    [32]byte
	UpdatedTS int64
	Context   DraftMentionContext
}

func (s *Store) ComposerDraft(ctx context.Context, key string) (ComposerDraft, error) {
	var draft ComposerDraft
	var metadata string
	var updatedTS int64
	err := s.DB.QueryRowContext(ctx, `
		SELECT d.text, d.updated_ts, coalesce(p.value, '') FROM most_draft d
		LEFT JOIN most_pref p ON p.scope = ? AND p.key = ?
		WHERE d.thread_key = ?`, draftMentionScope+key, draftMentionKey, key).Scan(&draft.Text, &updatedTS, &metadata)
	if errors.Is(err, sql.ErrNoRows) {
		return draft, nil
	}
	var stored draftMentionMetadata
	if err == nil && metadata != "" && json.Unmarshal([]byte(metadata), &stored) == nil &&
		stored.UpdatedTS == updatedTS && stored.Digest == sha256.Sum256([]byte(draft.Text)) && stored.Context.validFor(draft.Text) {
		draft.MentionContext = &stored.Context
	}
	return draft, err
}

// SetDraft writes a plain draft. Empty text deletes it.
func (s *Store) SetDraft(ctx context.Context, key, text string) error {
	return s.SetComposerDraft(ctx, key, ComposerDraft{Text: text})
}

// SetComposerDraft changes the plain row and the private local metadata together.
func (s *Store) SetComposerDraft(ctx context.Context, key string, draft ComposerDraft) error {
	if err := draft.Validate(); err != nil {
		return err
	}
	updatedTS := now()
	var metadata []byte
	if draft.MentionContext != nil {
		var err error
		metadata, err = json.Marshal(draftMentionMetadata{
			Digest: sha256.Sum256([]byte(draft.Text)), UpdatedTS: updatedTS, Context: *draft.MentionContext,
		})
		if err != nil {
			return err
		}
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if strings.TrimSpace(draft.Text) == "" {
		_, err = tx.ExecContext(ctx, `DELETE FROM most_draft WHERE thread_key = ?`, key)
	} else {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO most_draft (thread_key, text, updated_ts) VALUES (?, ?, ?)
			ON CONFLICT (thread_key) DO UPDATE SET text = excluded.text, updated_ts = excluded.updated_ts`, key, draft.Text, updatedTS)
	}
	if err != nil {
		return err
	}
	if err = setPref(ctx, tx, draftMentionScope+key, draftMentionKey, string(metadata)); err != nil {
		return err
	}
	return tx.Commit()
}

// ThreadDraft is the newest draft of a thread, for the hub preview.
type ThreadDraft struct {
	Text      string
	UpdatedTS int64
}

// ThreadDrafts maps each local thread ID with a draft to its newest draft.
func (s *Store) ThreadDrafts(ctx context.Context) (map[string]ThreadDraft, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT thread_key, text, updated_ts FROM most_draft ORDER BY updated_ts`)
	if err != nil {
		return nil, err
	}
	type row struct {
		key string
		d   ThreadDraft
	}
	var all []row
	for rows.Next() {
		var r row
		if err = rows.Scan(&r.key, &r.d.Text, &r.d.UpdatedTS); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out := map[string]ThreadDraft{}
	res := s.resolver()
	for _, r := range all {
		tid, err := res.resolve(ctx, r.key)
		if err != nil {
			return nil, err
		}
		if tid != "" {
			out[tid] = r.d // ascending, so the newest wins
		}
	}
	return out, nil
}

// ---- archive ----

// ArchiveThread archives a thread now. A message after this moment unarchives it (views.md).
func (s *Store) ArchiveThread(ctx context.Context, threadID string) error {
	return s.ArchiveThreadAt(ctx, threadID, now())
}

// ArchiveThreadAt archives the thread as of ts: activity after ts brings it back.
func (s *Store) ArchiveThreadAt(ctx context.Context, threadID string, ts int64) error {
	key, err := s.keyForThread(ctx, "most_archive", threadID)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO most_archive (thread_key, archived, archived_ts, updated_ts) VALUES (?, 1, ?, ?)
		ON CONFLICT (thread_key) DO UPDATE SET archived = 1, archived_ts = excluded.archived_ts, updated_ts = excluded.updated_ts`,
		key, ts, ts)
	return err
}

// UnarchiveThread unarchives every archive row that names the thread.
func (s *Store) UnarchiveThread(ctx context.Context, threadID string) error {
	keys, err := s.keysOf(ctx, "most_archive", threadID, false)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if _, err = s.DB.ExecContext(ctx, `UPDATE most_archive SET archived = 0, updated_ts = ? WHERE thread_key = ?`, now(), k); err != nil {
			return err
		}
	}
	return nil
}

// ArchivedThreads maps each thread with an archive row to the time it was archived. The thread is
// archived only while it has no activity after that time.
func (s *Store) ArchivedThreads(ctx context.Context) (map[string]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT thread_key, archived_ts FROM most_archive WHERE archived = 1`)
	if err != nil {
		return nil, err
	}
	keys := map[string]int64{}
	for rows.Next() {
		var k string
		var ts int64
		if err = rows.Scan(&k, &ts); err != nil {
			rows.Close()
			return nil, err
		}
		keys[k] = ts
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out := map[string]int64{}
	res := s.resolver()
	for k, ts := range keys {
		tid, err := res.resolve(ctx, k)
		if err != nil {
			return nil, err
		}
		if tid != "" && ts > out[tid] {
			out[tid] = ts
		}
	}
	return out, nil
}

// ---- reminders ----

// Reminder is a thread's snooze (views.md "Reminders and snooze"). Notify and Archive are true for
// every snooze set now; Archive is false on rows from the earlier Remind me without archiving.
type Reminder struct {
	Key       string `json:"-"`
	ThreadID  string `json:"-"`
	DueTS     int64  `json:"due_ts"`
	Notify    bool   `json:"notify"`
	Archive   bool   `json:"archive"`
	CreatedTS int64  `json:"created_ts"`
	FiredTS   int64  `json:"fired_ts,omitempty"`
}

// SetReminder gives a thread one snooze, replacing any other.
func (s *Store) SetReminder(ctx context.Context, threadID string, dueTS int64, notify, archive bool) error {
	return s.SetReminderAt(ctx, threadID, dueTS, notify, archive, now())
}

// SetReminderAt is SetReminder with the time it is set at (its created_ts).
func (s *Store) SetReminderAt(ctx context.Context, threadID string, dueTS int64, notify, archive bool, createdTS int64) error {
	keys, err := s.keysOf(ctx, "most_reminder", threadID, false)
	if err != nil {
		return err
	}
	key := ""
	if len(keys) > 0 {
		key = keys[0]
		for _, k := range keys[1:] {
			if _, err = s.DB.ExecContext(ctx, `DELETE FROM most_reminder WHERE thread_key = ?`, k); err != nil {
				return err
			}
		}
	} else if key, err = s.ThreadKeyFor(ctx, threadID); err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO most_reminder (thread_key, due_ts, notify, archive, created_ts, fired_ts) VALUES (?, ?, ?, ?, ?, NULL)
		ON CONFLICT (thread_key) DO UPDATE SET due_ts = excluded.due_ts, notify = excluded.notify, archive = excluded.archive,
			created_ts = excluded.created_ts, fired_ts = NULL`,
		key, dueTS, notify, archive, createdTS)
	return err
}

// ClearReminder deletes the thread's reminder and reports what was cleared (nil when none).
func (s *Store) ClearReminder(ctx context.Context, threadID string) (*Reminder, error) {
	keys, err := s.keysOf(ctx, "most_reminder", threadID, false)
	if err != nil || len(keys) == 0 {
		return nil, err
	}
	var cleared *Reminder
	for _, k := range keys {
		r, err := s.reminderByKey(ctx, k)
		if err != nil {
			return nil, err
		}
		if r != nil && cleared == nil {
			cleared = r
		}
		if err = s.DeleteReminder(ctx, k); err != nil {
			return nil, err
		}
	}
	return cleared, nil
}

// DeleteReminder deletes one reminder row by key.
func (s *Store) DeleteReminder(ctx context.Context, key string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM most_reminder WHERE thread_key = ?`, key)
	return err
}

// MarkReminderFired records that a reminder came due.
func (s *Store) MarkReminderFired(ctx context.Context, key string, ts int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_reminder SET fired_ts = ? WHERE thread_key = ?`, ts, key)
	return err
}

const reminderCols = `thread_key, due_ts, notify, archive, created_ts, COALESCE(fired_ts, 0)`

func scanReminder(row interface{ Scan(...any) error }) (*Reminder, error) {
	var r Reminder
	err := row.Scan(&r.Key, &r.DueTS, &r.Notify, &r.Archive, &r.CreatedTS, &r.FiredTS)
	return &r, err
}

func (s *Store) reminderByKey(ctx context.Context, key string) (*Reminder, error) {
	r, err := scanReminder(s.DB.QueryRowContext(ctx, `SELECT `+reminderCols+` FROM most_reminder WHERE thread_key = ?`, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

func (s *Store) queryReminders(ctx context.Context, where string, args ...any) ([]*Reminder, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+reminderCols+` FROM most_reminder `+where, args...)
	if err != nil {
		return nil, err
	}
	var out []*Reminder
	for rows.Next() {
		r, err := scanReminder(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	res := s.resolver()
	for _, r := range out {
		if r.ThreadID, err = res.resolve(ctx, r.Key); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DueReminders lists the reminders that have not fired and are due at ts, oldest first.
func (s *Store) DueReminders(ctx context.Context, ts int64) ([]*Reminder, error) {
	return s.queryReminders(ctx, `WHERE fired_ts IS NULL AND due_ts <= ? ORDER BY due_ts`, ts)
}

// NextReminderDue returns the earliest due time of a reminder that has not fired, or 0.
func (s *Store) NextReminderDue(ctx context.Context) (int64, error) {
	var ts sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT MIN(due_ts) FROM most_reminder WHERE fired_ts IS NULL`).Scan(&ts)
	return ts.Int64, err
}

// ThreadReminders maps each thread with a reminder to it.
func (s *Store) ThreadReminders(ctx context.Context) (map[string]*Reminder, error) {
	all, err := s.queryReminders(ctx, ``)
	if err != nil {
		return nil, err
	}
	out := map[string]*Reminder{}
	for _, r := range all {
		if r.ThreadID != "" {
			out[r.ThreadID] = r
		}
	}
	return out, nil
}

// ReminderOfConversation returns the snooze of the conversation's thread, fired or not, or nil.
func (s *Store) ReminderOfConversation(ctx context.Context, convID int64) (*Reminder, error) {
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_reminder`).Scan(&n); err != nil || n == 0 {
		return nil, err
	}
	c, err := s.GetConversation(ctx, convID)
	if err != nil || c == nil {
		return nil, err
	}
	tid := ThreadIDOf(c)
	all, err := s.queryReminders(ctx, ``)
	if err != nil {
		return nil, err
	}
	for _, r := range all {
		if r.ThreadID == tid {
			return r, nil
		}
	}
	return nil, nil
}

// FiredReminderOf returns the key of the fired reminder of the conversation's thread, or "".
func (s *Store) FiredReminderOf(ctx context.Context, convID int64) (string, error) {
	r, err := s.ReminderOfConversation(ctx, convID)
	if err != nil || r == nil || r.FiredTS == 0 {
		return "", err
	}
	return r.Key, nil
}

// sortTS is the hub sort key of an unpinned thread: its last activity, or the time its reminder
// fired when that is later, so a due reminder brings the row to the top (views.md).
func (t *Thread) sortTS() int64 {
	if t.Reminder != nil && t.Reminder.FiredTS > t.LastActivityTS {
		return t.Reminder.FiredTS
	}
	return t.LastActivityTS
}

// decorateThreads fills each hub row's draft, archive state and reminder.
func (s *Store) decorateThreads(ctx context.Context, threads []*Thread) error {
	drafts, err := s.ThreadDrafts(ctx)
	if err != nil {
		return err
	}
	archived, err := s.ArchivedThreads(ctx)
	if err != nil {
		return err
	}
	reminders, err := s.ThreadReminders(ctx)
	if err != nil {
		return err
	}
	labels, err := s.ThreadLabels(ctx)
	if err != nil {
		return err
	}
	scheduled, err := s.PendingScheduledCounts(ctx)
	if err != nil {
		return err
	}
	marks, err := s.PersonMarks(ctx)
	if err != nil {
		return err
	}
	for _, t := range threads {
		t.Labels = labels[t.ID]
		for _, c := range t.ConversationIDs {
			t.Scheduled += scheduled[c]
		}
		if d, ok := drafts[t.ID]; ok {
			t.Draft = d.Text
		}
		if ts, ok := archived[t.ID]; ok && t.LastActivityTS <= ts {
			t.Archived = true
		}
		if t.PersonID != nil && t.Kind == "person" {
			// people.md "Hiding, blocking and forgetting": a blocked person's thread stays archived
			// and silent; a hidden one is left out until a message after the hide.
			if m, ok := marks[*t.PersonID]; ok {
				if m.Blocked {
					t.Blocked, t.Archived, t.UnreadCount, t.UnreadMention = true, true, 0, false
				} else if m.Hidden && t.LastActivityTS <= m.HiddenTS {
					t.Hidden = true
				}
			}
		}
		if r, ok := reminders[t.ID]; ok {
			// A new message brings a snoozed thread back early, still marked; it fires at its time
			// unless the user opens the thread first (views.md "Reminders and snooze").
			t.Reminder = r
		}
	}
	return nil
}

func hasAnyLabel(have, want []int64) bool {
	for _, h := range have {
		for _, w := range want {
			if h == w {
				return true
			}
		}
	}
	return false
}
