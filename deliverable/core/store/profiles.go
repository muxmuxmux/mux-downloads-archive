package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Profiles (views.md "Profiles", data-model.md "Profiles"): Global and the user's custom profiles.
// A conversation is in the profile its thread is assigned to; otherwise in every custom profile that
// claims it (through its account, GitHub organization or repository, the most specific of these
// winning, or its person for a person thread) and does not exclude its thread; otherwise in Global.

const (
	// GlobalProfile is the built-in profile of everything no custom profile claims.
	GlobalProfile = "global"
	// EverythingProfile is the view with no profile filter; it is not a stored profile.
	EverythingProfile = "everything"
)

// Member modes of most_profile_member.
const (
	MemberInclude = "include" // an account or person member
	MemberAssign  = "assign"  // a thread assigned to the profile
	MemberExclude = "exclude" // a thread excluded from the profile
)

// Window is one weekly window of a schedule: days 1 (Monday) to 7, "HH:MM" times. An end at or
// before the start crosses midnight.
type Window struct {
	Days  []int  `json:"days"`
	Start string `json:"start"`
	End   string `json:"end"`
}

// ProfileMember is one member row, with what it currently names.
type ProfileMember struct {
	Key     string `json:"key"`
	Mode    string `json:"mode"`
	AddedTS int64  `json:"added_ts"`
	// ThreadID is the local thread the key names now: "p:<id>" for a person, or a thread ID.
	ThreadID string `json:"thread_id,omitempty"`
	PersonID int64  `json:"person_id,omitempty"`
	// AccountID is set for an account member, and for a repository member (its account).
	AccountID string `json:"account_id,omitempty"`
	// Repo is "owner/name" of a repository member, name "*" for every repository of the owner.
	Repo string `json:"repo,omitempty"`
}

// Profile is one row of most_profile with its members.
type Profile struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Icon       string          `json:"icon"`
	Color      string          `json:"color"`
	Position   int             `json:"position"`
	Notify     string          `json:"notify"`
	MutedUntil int64           `json:"muted_until"`
	Schedule   []Window        `json:"schedule"`
	Outside    string          `json:"outside"`
	SummaryTS  int64           `json:"summary_ts"`
	CreatedTS  int64           `json:"created_ts"`
	UpdatedTS  int64           `json:"updated_ts"`
	Members    []ProfileMember `json:"members"`
	// UnreadThreads is filled by the API: the profile's unread threads.
	UnreadThreads int `json:"unread_threads"`
}

// Builtin reports whether the profile is Global.
func (p *Profile) Builtin() bool { return p.ID == GlobalProfile }

func newProfileID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

const profileCols = `id, name, icon, color, position, notify, muted_until, schedule, outside, summary_ts, created_ts, updated_ts`

func scanProfile(row interface{ Scan(...any) error }) (*Profile, error) {
	var p Profile
	var sched string
	if err := row.Scan(&p.ID, &p.Name, &p.Icon, &p.Color, &p.Position, &p.Notify, &p.MutedUntil, &sched,
		&p.Outside, &p.SummaryTS, &p.CreatedTS, &p.UpdatedTS); err != nil {
		return nil, err
	}
	p.Schedule = []Window{}
	if sched != "" {
		_ = json.Unmarshal([]byte(sched), &p.Schedule)
	}
	p.Members = []ProfileMember{}
	return &p, nil
}

// ListProfiles returns Global, then the custom profiles in the user's order, with their members.
func (s *Store) ListProfiles(ctx context.Context) ([]*Profile, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT `+profileCols+` FROM most_profile
		ORDER BY CASE WHEN id = 'global' THEN 0 ELSE 1 END, position, created_ts, id`)
	if err != nil {
		return nil, err
	}
	var out []*Profile
	byID := map[string]*Profile{}
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
		byID[p.ID] = p
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	members, err := s.profileMembers(ctx)
	if err != nil {
		return nil, err
	}
	r := s.resolver()
	for _, m := range members {
		p := byID[m.profileID]
		if p == nil {
			continue
		}
		pm := ProfileMember{Key: m.key, Mode: m.mode, AddedTS: m.added}
		if strings.HasPrefix(m.key, "acct:") {
			pm.AccountID = strings.TrimPrefix(m.key, "acct:")
		} else if acc, owner, name, ok := ParseRepoKey(m.key); ok {
			pm.AccountID, pm.Repo = acc, owner+"/"+name
		} else if strings.HasPrefix(m.key, "repo:") {
			continue
		} else if tid, err := r.resolve(ctx, m.key); err != nil {
			return nil, err
		} else {
			pm.ThreadID = tid
			if k, id, err := ParseThreadID(tid); err == nil && k == 'p' {
				pm.PersonID = id
			}
		}
		p.Members = append(p.Members, pm)
	}
	return out, nil
}

// GetProfile returns one profile with its members, or nil.
func (s *Store) GetProfile(ctx context.Context, id string) (*Profile, error) {
	all, err := s.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if p.ID == id {
			return p, nil
		}
	}
	return nil, nil
}

type memberRow struct {
	profileID, key, mode string
	added                int64
}

func (s *Store) profileMembers(ctx context.Context) ([]memberRow, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT profile_id, member_key, mode, added_ts FROM most_profile_member ORDER BY added_ts, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []memberRow
	for rows.Next() {
		var m memberRow
		if err = rows.Scan(&m.profileID, &m.key, &m.mode, &m.added); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CreateProfile adds a custom profile at the end of the order.
func (s *Store) CreateProfile(ctx context.Context, name, icon, color string) (*Profile, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("a profile needs a name")
	}
	var pos int
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(position), 0) + 1 FROM most_profile`).Scan(&pos); err != nil {
		return nil, err
	}
	id := newProfileID()
	ts := now()
	// summary_ts starts now, so a new profile never summarises what came before it.
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO most_profile (id, name, icon, color, position, summary_ts, created_ts, updated_ts)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, name, icon, color, pos, ts, ts, ts); err != nil {
		return nil, err
	}
	return s.GetProfile(ctx, id)
}

// ProfileSettings is what the editor changes on a profile.
type ProfileSettings struct {
	Name       *string   `json:"name,omitempty"`
	Icon       *string   `json:"icon,omitempty"`
	Color      *string   `json:"color,omitempty"`
	Notify     *string   `json:"notify,omitempty"`
	MutedUntil *int64    `json:"muted_until,omitempty"`
	Schedule   *[]Window `json:"schedule,omitempty"`
	Outside    *string   `json:"outside,omitempty"`
}

// UpdateProfile applies the given settings, to Global as to any profile.
func (s *Store) UpdateProfile(ctx context.Context, id string, u ProfileSettings) (*Profile, error) {
	p, err := s.GetProfile(ctx, id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("no profile %q", id)
	}
	// Global is renamed and recoloured like any profile; only its membership is special (views.md).
	if u.Name != nil {
		if n := strings.TrimSpace(*u.Name); n != "" {
			p.Name = n
		}
	}
	if u.Icon != nil {
		p.Icon = *u.Icon
	}
	if u.Color != nil {
		p.Color = *u.Color
	}
	if u.Notify != nil {
		if !oneOf(*u.Notify, "on", "silent", "off") {
			return nil, fmt.Errorf("invalid notify %q", *u.Notify)
		}
		p.Notify = *u.Notify
	}
	if u.MutedUntil != nil {
		p.MutedUntil = *u.MutedUntil
	}
	if u.Outside != nil {
		if !oneOf(*u.Outside, "mute", "silent", "summary") {
			return nil, fmt.Errorf("invalid outside %q", *u.Outside)
		}
		p.Outside = *u.Outside
	}
	sched := ""
	if u.Schedule != nil {
		p.Schedule = *u.Schedule
		// A changed schedule summarises only what is held from now on.
		p.SummaryTS = now()
	}
	if err = ValidateWindows(p.Schedule); err != nil {
		return nil, err
	}
	if len(p.Schedule) > 0 {
		b, _ := json.Marshal(p.Schedule)
		sched = string(b)
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE most_profile SET name = ?, icon = ?, color = ?, notify = ?, muted_until = ?,
		schedule = ?, outside = ?, summary_ts = ?, updated_ts = ? WHERE id = ?`,
		p.Name, p.Icon, p.Color, p.Notify, p.MutedUntil, sched, p.Outside, p.SummaryTS, now(), id)
	if err != nil {
		return nil, err
	}
	return s.GetProfile(ctx, id)
}

// SetProfileSummaryTS records how far the profile's last summary reached.
func (s *Store) SetProfileSummaryTS(ctx context.Context, id string, ts int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_profile SET summary_ts = ? WHERE id = ?`, ts, id)
	return err
}

// DeleteProfile deletes a custom profile and its member rows.
func (s *Store) DeleteProfile(ctx context.Context, id string) error {
	if id == GlobalProfile {
		return errors.New("Global cannot be deleted")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_profile_member WHERE profile_id = ?`, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_profile WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ReorderProfiles sets the custom profiles' order.
func (s *Store) ReorderProfiles(ctx context.Context, ids []string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ts := now()
	for i, id := range ids {
		if id == GlobalProfile {
			continue
		}
		if _, err = tx.ExecContext(ctx, `UPDATE most_profile SET position = ?, updated_ts = ? WHERE id = ?`, i+1, ts, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) profileExists(ctx context.Context, id string) error {
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_profile WHERE id = ?`, id).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("no profile %q", id)
	}
	return nil
}

// SetAccountMember adds or removes an account member of a custom profile.
func (s *Store) SetAccountMember(ctx context.Context, profileID, accountID string, member bool) error {
	if profileID == GlobalProfile {
		return errors.New("Global has no members")
	}
	if err := s.profileExists(ctx, profileID); err != nil {
		return err
	}
	key := "acct:" + accountID
	if !member {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM most_profile_member WHERE profile_id = ? AND member_key = ? AND mode = ?`, profileID, key, MemberInclude)
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO most_profile_member (profile_id, member_key, mode, added_ts) VALUES (?, ?, ?, ?)`,
		profileID, key, MemberInclude, now())
	return err
}

// SetPersonMember adds or removes a person member of a custom profile. Removing deletes every key
// that names the person now (two persons with keys may have merged).
func (s *Store) SetPersonMember(ctx context.Context, profileID string, personID int64, member bool) error {
	if profileID == GlobalProfile {
		return errors.New("Global has no members")
	}
	if err := s.profileExists(ctx, profileID); err != nil {
		return err
	}
	tid := PersonThreadID(personID)
	keys, err := s.profileKeysOf(ctx, profileID, MemberInclude, tid)
	if err != nil {
		return err
	}
	if !member {
		return s.deleteProfileKeys(ctx, profileID, MemberInclude, keys)
	}
	if len(keys) > 0 {
		return nil
	}
	key, err := s.pinKeyFor(ctx, tid)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(key, "person:") {
		return fmt.Errorf("person %d has no identity", personID)
	}
	_, err = s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO most_profile_member (profile_id, member_key, mode, added_ts) VALUES (?, ?, ?, ?)`,
		profileID, key, MemberInclude, now())
	return err
}

// profileKeysOf returns the keys of a profile's rows of one mode that name the thread now. An empty
// profileID matches every profile.
func (s *Store) profileKeysOf(ctx context.Context, profileID, mode, threadID string) ([]memberRow, error) {
	all, err := s.profileMembers(ctx)
	if err != nil {
		return nil, err
	}
	r := s.resolver()
	var out []memberRow
	for _, m := range all {
		if m.mode != mode || (profileID != "" && m.profileID != profileID) || strings.HasPrefix(m.key, "acct:") || strings.HasPrefix(m.key, "repo:") {
			continue
		}
		tid, err := r.resolve(ctx, m.key)
		if err != nil {
			return nil, err
		}
		if tid == threadID {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *Store) deleteProfileKeys(ctx context.Context, profileID, mode string, rows []memberRow) error {
	for _, m := range rows {
		pid := profileID
		if pid == "" {
			pid = m.profileID
		}
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM most_profile_member WHERE profile_id = ? AND member_key = ? AND mode = ?`,
			pid, m.key, mode); err != nil {
			return err
		}
	}
	return nil
}

// AssignThread assigns a thread to one profile (Global included), removing its other assignments
// and its exclusions. An empty profileID returns the thread to automatic.
func (s *Store) AssignThread(ctx context.Context, threadID, profileID string) error {
	if _, _, err := ParseThreadID(threadID); err != nil {
		return err
	}
	if profileID != "" {
		if err := s.profileExists(ctx, profileID); err != nil {
			return err
		}
	}
	assigned, err := s.profileKeysOf(ctx, "", MemberAssign, threadID)
	if err != nil {
		return err
	}
	if err = s.deleteProfileKeys(ctx, "", MemberAssign, assigned); err != nil {
		return err
	}
	if profileID == "" {
		return nil
	}
	excluded, err := s.profileKeysOf(ctx, "", MemberExclude, threadID)
	if err != nil {
		return err
	}
	if err = s.deleteProfileKeys(ctx, "", MemberExclude, excluded); err != nil {
		return err
	}
	key, err := s.ThreadKeyFor(ctx, threadID)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT OR REPLACE INTO most_profile_member (profile_id, member_key, mode, added_ts) VALUES (?, ?, ?, ?)`,
		profileID, key, MemberAssign, now())
	return err
}

// ExcludeThread excludes a thread from a custom profile, or undoes it. Excluding a thread from the
// profile it is assigned to removes the assignment.
func (s *Store) ExcludeThread(ctx context.Context, threadID, profileID string, excluded bool) error {
	if _, _, err := ParseThreadID(threadID); err != nil {
		return err
	}
	if profileID == GlobalProfile {
		return errors.New("nothing can be excluded from Global")
	}
	if err := s.profileExists(ctx, profileID); err != nil {
		return err
	}
	rows, err := s.profileKeysOf(ctx, profileID, MemberExclude, threadID)
	if err != nil {
		return err
	}
	if !excluded {
		return s.deleteProfileKeys(ctx, profileID, MemberExclude, rows)
	}
	assigned, err := s.profileKeysOf(ctx, profileID, MemberAssign, threadID)
	if err != nil {
		return err
	}
	if err = s.deleteProfileKeys(ctx, profileID, MemberAssign, assigned); err != nil {
		return err
	}
	if len(rows) > 0 {
		return nil
	}
	key, err := s.ThreadKeyFor(ctx, threadID)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO most_profile_member (profile_id, member_key, mode, added_ts) VALUES (?, ?, ?, ?)`,
		profileID, key, MemberExclude, now())
	return err
}

// ReanchorProfileKeys moves person keys whose anchor identity was split off a person to the key that
// stayed (people.md "Profiles").
func (s *Store) ReanchorProfileKeys(ctx context.Context, offKeys map[string]bool, stayKey string) error {
	all, err := s.profileMembers(ctx)
	if err != nil {
		return err
	}
	for _, m := range all {
		if !offKeys[m.key] {
			continue
		}
		if _, err = s.DB.ExecContext(ctx, `DELETE FROM most_profile_member WHERE profile_id = ? AND member_key = ? AND mode = ?`, m.profileID, m.key, m.mode); err != nil {
			return err
		}
		if _, err = s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO most_profile_member (profile_id, member_key, mode, added_ts) VALUES (?, ?, ?, ?)`,
			m.profileID, stayKey, m.mode, m.added); err != nil {
			return err
		}
	}
	return nil
}

// ---- membership ----

// Membership answers which profiles a conversation is in. It is a snapshot of the profile members
// with their keys resolved to local threads.
type Membership struct {
	// Order lists Global, then the custom profiles in the user's order.
	Order    []string
	rank     map[string]int
	accounts map[string][]string        // account ID -> custom profiles
	persons  map[int64][]string         // person ID -> custom profiles
	repos    map[string][]string        // repository member key -> custom profiles
	assigned map[string]string          // thread ID -> profile
	excluded map[string]map[string]bool // thread ID -> profiles
	byID     map[string]*Profile        // every profile
}

// LoadMembership reads the profiles and resolves their keys.
func (s *Store) LoadMembership(ctx context.Context) (*Membership, error) {
	profiles, err := s.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	m := &Membership{rank: map[string]int{}, accounts: map[string][]string{}, persons: map[int64][]string{}, repos: map[string][]string{},
		assigned: map[string]string{}, excluded: map[string]map[string]bool{}, byID: map[string]*Profile{}}
	for i, p := range profiles {
		m.Order = append(m.Order, p.ID)
		m.rank[p.ID] = i
		m.byID[p.ID] = p
	}
	// Members come in added order, so the earliest assignment of a thread wins.
	for _, id := range m.Order {
		for _, pm := range m.byID[id].Members {
			switch pm.Mode {
			case MemberInclude:
				if id == GlobalProfile {
					continue
				}
				if pm.Repo != "" {
					owner, name, _ := strings.Cut(pm.Repo, "/")
					key := RepoKey(pm.AccountID, owner, name)
					m.repos[key] = appendUnique(m.repos[key], id)
				} else if pm.AccountID != "" {
					m.accounts[pm.AccountID] = appendUnique(m.accounts[pm.AccountID], id)
				} else if pm.PersonID != 0 {
					m.persons[pm.PersonID] = appendUnique(m.persons[pm.PersonID], id)
				}
			case MemberExclude:
				if pm.ThreadID != "" {
					if m.excluded[pm.ThreadID] == nil {
						m.excluded[pm.ThreadID] = map[string]bool{}
					}
					m.excluded[pm.ThreadID][id] = true
				}
			}
		}
	}
	type assignment struct {
		tid, profile string
		added        int64
	}
	var as []assignment
	for _, id := range m.Order {
		for _, pm := range m.byID[id].Members {
			if pm.Mode == MemberAssign && pm.ThreadID != "" {
				as = append(as, assignment{pm.ThreadID, id, pm.AddedTS})
			}
		}
	}
	sort.SliceStable(as, func(i, j int) bool { return as[i].added < as[j].added })
	for _, a := range as {
		if _, ok := m.assigned[a.tid]; !ok {
			m.assigned[a.tid] = a.profile
		}
	}
	return m, nil
}

// Profile returns one profile of the snapshot, or nil.
func (m *Membership) Profile(id string) *Profile { return m.byID[id] }

// HasCustom reports whether there is any custom profile.
func (m *Membership) HasCustom() bool { return len(m.Order) > 1 }

// Claim is a custom profile's claim on a conversation, and how.
type Claim struct {
	ProfileID string `json:"profile_id"`
	ByAccount bool   `json:"by_account"`
	ByPerson  bool   `json:"by_person"`
	// ByRepo is a claim through a GitHub organization or repository member (github.md "Repositories").
	ByRepo bool `json:"by_repo,omitempty"`
	// Scope is the member key the claim comes through: "acct:<account id>", or
	// "repo:<account id>/<owner>/<name>" with name "*" for an organization. Empty for a claim
	// through a person member only.
	Scope string `json:"scope,omitempty"`
	level int
}

// Scope specificity (views.md "Which profile a conversation is in"): an account holds its GitHub
// organizations, and an organization its repositories. Of the claims on this ladder only the most
// specific remain; a person member is not on it.
const (
	levelNone = iota
	levelAccount
	levelOwner
	levelRepo
)

// scopeLevel is how specific a member key is: an account, a GitHub organization or a repository.
func scopeLevel(key string) int {
	if strings.HasPrefix(key, "acct:") {
		return levelAccount
	}
	if _, _, name, ok := ParseRepoKey(key); ok {
		if name == "*" {
			return levelOwner
		}
		return levelRepo
	}
	return levelNone
}

// Claims lists the custom profiles that claim a conversation, ignoring assignments; excluded
// profiles are left out unless withExcluded is set. Of the account, organization and repository
// claims only the most specific remain, so an organization member outranks another profile's
// account member instead of making the conversation ambiguous.
func (m *Membership) Claims(c *Conversation, withExcluded bool) []Claim {
	out, _ := m.claims(c, withExcluded)
	return out
}

// claims is Claims, plus the profiles whose broader claim a more specific one outranked.
func (m *Membership) claims(c *Conversation, withExcluded bool) (out []Claim, outranked []string) {
	tid := ThreadIDOf(c)
	var all []Claim
	get := func(id string) *Claim {
		for i := range all {
			if all[i].ProfileID == id {
				return &all[i]
			}
		}
		all = append(all, Claim{ProfileID: id})
		return &all[len(all)-1]
	}
	scope := func(id, key string) {
		cl := get(id)
		if l := scopeLevel(key); l > cl.level {
			cl.level, cl.Scope = l, key
		}
	}
	for _, id := range m.accounts[c.AccountID] {
		scope(id, "acct:"+c.AccountID)
	}
	// A repository member claims its repository's GitHub threads on its account.
	for _, key := range repoMatchKeys(c) {
		for _, id := range m.repos[key] {
			scope(id, key)
		}
	}
	// A person member claims only the person's own thread; groups follow their account.
	if c.ThreadKind == "person" && c.ThreadPersonID != nil {
		for _, id := range m.persons[*c.ThreadPersonID] {
			get(id).ByPerson = true
		}
	}
	// The most specific scope among the profiles that do not exclude the thread wins, so excluding
	// it from the most specific profile hands it to the next most specific claim.
	top := levelNone
	for _, cl := range all {
		if !m.excluded[tid][cl.ProfileID] && cl.level > top {
			top = cl.level
		}
	}
	for _, cl := range all {
		excluded := m.excluded[tid][cl.ProfileID]
		if excluded && !withExcluded {
			continue
		}
		if cl.level != levelNone && cl.level < top {
			if !excluded {
				outranked = append(outranked, cl.ProfileID)
			}
			cl.level, cl.Scope = levelNone, ""
		}
		switch {
		case cl.level == levelAccount:
			cl.ByAccount = true
		case cl.level > levelAccount:
			cl.ByRepo = true
		case !cl.ByPerson:
			continue
		}
		out = append(out, cl)
	}
	sort.SliceStable(out, func(i, j int) bool { return m.rank[out[i].ProfileID] < m.rank[out[j].ProfileID] })
	sort.SliceStable(outranked, func(i, j int) bool { return m.rank[outranked[i]] < m.rank[outranked[j]] })
	return out, outranked
}

// Assigned returns the profile a thread is assigned to, or "".
func (m *Membership) Assigned(threadID string) string { return m.assigned[threadID] }

// Excluded reports whether a thread is excluded from a profile.
func (m *Membership) Excluded(threadID, profileID string) bool {
	return m.excluded[threadID][profileID]
}

// Of returns the profiles a conversation is in, in profile order: its thread's assignment, else
// the custom profiles that claim it, else Global.
func (m *Membership) Of(c *Conversation) []string {
	if c.ArchiveProfile != "" {
		return []string{c.ArchiveProfile}
	}
	if a := m.assigned[ThreadIDOf(c)]; a != "" {
		return []string{a}
	}
	claims := m.Claims(c, false)
	if len(claims) == 0 {
		return []string{GlobalProfile}
	}
	out := make([]string, len(claims))
	for i, cl := range claims {
		out[i] = cl.ProfileID
	}
	return out
}

// In reports whether a conversation is in a profile. Everything (or "") holds every conversation.
func (m *Membership) In(c *Conversation, profileID string) bool {
	if profileID == "" || profileID == EverythingProfile {
		return true
	}
	for _, id := range m.Of(c) {
		if id == profileID {
			return true
		}
	}
	return false
}

// Rank orders profiles: Global first, then the user's order.
func (m *Membership) Rank(id string) int {
	if r, ok := m.rank[id]; ok {
		return r
	}
	return len(m.Order)
}

// ---- light conversation scans ----

// convLite is the part of a conversation membership needs, without the hub's previews.
func (s *Store) liteConversations(ctx context.Context, where string, args ...any) ([]*Conversation, error) {
	q := `SELECT c.id, c.account_id, coalesce(a.network,ac.network,''), c.native_id, c.kind, c.title, c.last_activity_ts,
		c.unread_count, c.muted, c.thread_kind, c.thread_person_id, c.thread_group_id, coalesce(ap.profile_id,'')
		FROM most_conversation c LEFT JOIN most_account a ON a.id = c.account_id
		LEFT JOIN most_archive_chat ap ON c.account_id='archive-chat:'||ap.archive_chat_id AND ap.conversation_id=c.id
		LEFT JOIN most_current_archive_conversation ac ON ac.id=ap.archive_chat_id`
	if where != "" {
		q += ` WHERE ` + where
	}
	rows, err := s.queryer().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Conversation
	for rows.Next() {
		var c Conversation
		var person, group sql.NullInt64
		if err = rows.Scan(&c.ID, &c.AccountID, &c.Network, &c.NativeID, &c.Kind, &c.Title, &c.LastActivityTS,
			&c.UnreadCount, &c.Muted, &c.ThreadKind, &person, &group, &c.ArchiveProfile); err != nil {
			return nil, err
		}
		c.ArchiveReadOnly = c.ArchiveProfile != ""
		if person.Valid {
			v := person.Int64
			c.ThreadPersonID = &v
		}
		if group.Valid {
			v := group.Int64
			c.ThreadGroupID = &v
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// ConversationLite returns one conversation without previews, or nil.
func (s *Store) ConversationLite(ctx context.Context, id int64) (*Conversation, error) {
	cs, err := s.liteConversations(ctx, `c.id = ?`, id)
	if err != nil || len(cs) == 0 {
		return nil, err
	}
	return cs[0], nil
}

// ProfileScope returns the conversations in a profile and the persons whose own thread has one, for
// scoping search (views.md "Search and filters").
func (s *Store) ProfileScope(ctx context.Context, profileID string) (convs map[int64]bool, persons map[int64]bool, err error) {
	m, err := s.LoadMembership(ctx)
	if err != nil {
		return nil, nil, err
	}
	all, err := s.liteConversations(ctx, ``)
	if err != nil {
		return nil, nil, err
	}
	convs, persons = map[int64]bool{}, map[int64]bool{}
	for _, c := range all {
		if m.In(c, profileID) {
			convs[c.ID] = true
			if c.ThreadKind == "person" && c.ThreadPersonID != nil {
				persons[*c.ThreadPersonID] = true
			}
		}
	}
	return convs, persons, nil
}

// ProfileUnread counts each profile's unread, unarchived threads (the switcher's badges, views.md),
// and Everything's under EverythingProfile.
func (s *Store) ProfileUnread(ctx context.Context) (map[string]int, error) {
	m, err := s.LoadMembership(ctx)
	if err != nil {
		return nil, err
	}
	convs, err := s.liteConversations(ctx, `c.last_activity_ts > 0 AND NOT EXISTS (SELECT 1 FROM most_request_chat rc WHERE rc.conversation_id = c.id)`)
	if err != nil {
		return nil, err
	}
	archived, err := s.ArchivedThreads(ctx)
	if err != nil {
		return nil, err
	}
	type agg struct {
		last   int64
		unread bool
	}
	per := map[string]map[string]*agg{} // profile -> thread -> state
	note := func(profile, tid string, c *Conversation) {
		if per[profile] == nil {
			per[profile] = map[string]*agg{}
		}
		a := per[profile][tid]
		if a == nil {
			a = &agg{}
			per[profile][tid] = a
		}
		a.last = max(a.last, c.LastActivityTS)
		a.unread = a.unread || c.UnreadCount > 0
	}
	for _, c := range convs {
		tid := ThreadIDOf(c)
		note(EverythingProfile, tid, c)
		for _, p := range m.Of(c) {
			note(p, tid, c)
		}
	}
	out := map[string]int{}
	for _, id := range append([]string{EverythingProfile}, m.Order...) {
		n := 0
		for tid, a := range per[id] {
			if ts, ok := archived[tid]; ok && a.last <= ts {
				continue
			}
			if a.unread {
				n++
			}
		}
		out[id] = n
	}
	return out, nil
}

// ---- matches and ambiguity ----

// OtherClaim is another custom profile's claim on a thread.
type OtherClaim struct {
	ProfileID  string   `json:"profile_id"`
	ByAccount  bool     `json:"by_account"`
	ByPerson   bool     `json:"by_person"`
	ByRepo     bool     `json:"by_repo,omitempty"`
	AccountIDs []string `json:"account_ids"`
	Repos      []string `json:"repos,omitempty"`
	// Scopes are the member keys of its claim (see Claim.Scope).
	Scopes []string `json:"scopes,omitempty"`
}

// ProfileMatch is one thread a profile holds or would hold (views.md "Matches and ambiguity").
type ProfileMatch struct {
	ThreadID string `json:"thread_id"`
	Kind     string `json:"kind"`
	PersonID *int64 `json:"person_id,omitempty"`
	Title    string `json:"title"`
	Avatar   string `json:"avatar,omitempty"`
	// Reason is "account", "person", "repository", "both" or "assigned".
	Reason     string   `json:"reason"`
	AccountIDs []string `json:"account_ids"`
	// Repos are the repositories ("owner/name") that bring the thread into this profile.
	Repos     []string     `json:"repos,omitempty"`
	Networks  []string     `json:"networks"`
	Assigned  bool         `json:"assigned"`
	Excluded  bool         `json:"excluded"`
	Ambiguous bool         `json:"ambiguous"`
	Others    []OtherClaim `json:"others"`
	LastTS    int64        `json:"last_activity_ts"`
	// Scopes are the member keys that bring the thread into this profile (see Claim.Scope).
	Scopes []string `json:"scopes,omitempty"`
	// ByPerson is set when a person member brings the thread into this profile.
	ByPerson bool `json:"by_person,omitempty"`
	// Outranks are the custom profiles whose broader account or organization member also covers
	// the thread; this profile's more specific member wins, so they are not a conflict.
	Outranks []string `json:"outranks,omitempty"`
}

// ProfileMatches lists the threads a profile holds, the ones assigned to it and the ones excluded
// from it, ambiguous ones first. For Global it lists the threads assigned to Global.
func (s *Store) ProfileMatches(ctx context.Context, profileID string) ([]*ProfileMatch, error) {
	m, err := s.LoadMembership(ctx)
	if err != nil {
		return nil, err
	}
	if m.Profile(profileID) == nil {
		return nil, fmt.Errorf("no profile %q", profileID)
	}
	convs, err := s.liteConversations(ctx, `c.last_activity_ts > 0 AND NOT EXISTS (SELECT 1 FROM most_request_chat rc WHERE rc.conversation_id = c.id)`)
	if err != nil {
		return nil, err
	}
	byThread := map[string]*ProfileMatch{}
	var order []*ProfileMatch
	others := map[string]map[string]*OtherClaim{}
	for _, c := range convs {
		tid := ThreadIDOf(c)
		assigned := m.Assigned(tid)
		claims, outranked := m.claims(c, true)
		var mine *Claim
		for i := range claims {
			if claims[i].ProfileID == profileID {
				mine = &claims[i]
			}
		}
		excluded := m.Excluded(tid, profileID)
		if assigned != profileID && (mine == nil || assigned != "") && !(excluded && mine != nil) {
			continue
		}
		pm := byThread[tid]
		if pm == nil {
			pm = &ProfileMatch{ThreadID: tid, Kind: c.ThreadKind, Title: c.Title, AccountIDs: []string{}, Networks: []string{},
				Others: []OtherClaim{}, Assigned: assigned == profileID, Excluded: excluded}
			if c.ThreadKind == "person" && c.ThreadPersonID != nil {
				pid := *c.ThreadPersonID
				pm.PersonID = &pid
			} else if c.ThreadKind == "person" {
				pm.Kind = "standalone"
			}
			byThread[tid] = pm
			order = append(order, pm)
			others[tid] = map[string]*OtherClaim{}
		}
		pm.LastTS = max(pm.LastTS, c.LastActivityTS)
		pm.Networks = appendUnique(pm.Networks, c.Network)
		if mine != nil {
			if mine.ByAccount {
				pm.AccountIDs = appendUnique(pm.AccountIDs, c.AccountID)
			}
			if mine.ByRepo {
				pm.Repos = appendUnique(pm.Repos, GitHubRepoOf(c))
			}
			pm.ByPerson = pm.ByPerson || mine.ByPerson
			if mine.Scope != "" {
				pm.Scopes = appendUnique(pm.Scopes, mine.Scope)
				for _, id := range outranked {
					if id != profileID {
						pm.Outranks = appendUnique(pm.Outranks, id)
					}
				}
			}
			switch r := reasonOf(*mine); {
			case pm.Reason == "":
				pm.Reason = r
			case pm.Reason != r:
				pm.Reason = "both"
			}
		}
		for _, cl := range claims {
			if cl.ProfileID == profileID || m.Excluded(tid, cl.ProfileID) {
				continue
			}
			o := others[tid][cl.ProfileID]
			if o == nil {
				o = &OtherClaim{ProfileID: cl.ProfileID, AccountIDs: []string{}}
				others[tid][cl.ProfileID] = o
			}
			o.ByAccount = o.ByAccount || cl.ByAccount
			o.ByPerson = o.ByPerson || cl.ByPerson
			o.ByRepo = o.ByRepo || cl.ByRepo
			if cl.ByAccount {
				o.AccountIDs = appendUnique(o.AccountIDs, c.AccountID)
			}
			if cl.ByRepo {
				o.Repos = appendUnique(o.Repos, GitHubRepoOf(c))
			}
			if cl.Scope != "" {
				o.Scopes = appendUnique(o.Scopes, cl.Scope)
			}
		}
	}
	if err = s.titleMatches(ctx, order); err != nil {
		return nil, err
	}
	for _, pm := range order {
		if pm.Assigned {
			pm.Reason = "assigned"
		} else if pm.Reason == "" {
			pm.Reason = "account"
		}
		for _, o := range others[pm.ThreadID] {
			pm.Others = append(pm.Others, *o)
		}
		sort.Slice(pm.Others, func(i, j int) bool { return m.Rank(pm.Others[i].ProfileID) < m.Rank(pm.Others[j].ProfileID) })
		// Ambiguous: another custom profile also claims the thread, and no assignment settles it.
		pm.Ambiguous = !pm.Assigned && !pm.Excluded && len(pm.Others) > 0
		sort.Strings(pm.Networks)
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a.Ambiguous != b.Ambiguous {
			return a.Ambiguous
		}
		if a.Excluded != b.Excluded {
			return !a.Excluded
		}
		return a.LastTS > b.LastTS
	})
	return order, nil
}

func reasonOf(cl Claim) string {
	n := 0
	for _, b := range []bool{cl.ByAccount, cl.ByPerson, cl.ByRepo} {
		if b {
			n++
		}
	}
	switch {
	case n > 1:
		return "both"
	case cl.ByPerson:
		return "person"
	case cl.ByRepo:
		return "repository"
	}
	return "account"
}

// titleMatches names person threads by their person, as the hub does.
func (s *Store) titleMatches(ctx context.Context, ms []*ProfileMatch) error {
	persons, err := s.personInfos(ctx)
	if err != nil {
		return err
	}
	for _, pm := range ms {
		if pm.PersonID == nil {
			if pm.Title == "" {
				// An unnamed group is named by its members, as on the hub.
				if _, id, err := ParseThreadID(pm.ThreadID); err == nil {
					if c, err := s.GetConversation(ctx, id); err == nil && c != nil {
						pm.Title, pm.Avatar = c.Title, c.Avatar
					}
				}
			}
			continue
		}
		if p, ok := persons[*pm.PersonID]; ok {
			if p.name != "" {
				pm.Title = p.name
			}
			pm.Avatar = p.avatar
		}
	}
	return nil
}

// ThreadProfiles is what the Profile… menu shows for one thread.
type ThreadProfiles struct {
	Assigned string   `json:"assigned"`
	Profiles []string `json:"profiles"`
	Claims   []Claim  `json:"claims"`
	Excluded []string `json:"excluded"`
}

// ProfilesOfThread returns the profiles a thread is in, its assignment, the custom profiles that
// claim it and the ones it is excluded from.
func (s *Store) ProfilesOfThread(ctx context.Context, threadID string) (*ThreadProfiles, error) {
	m, err := s.LoadMembership(ctx)
	if err != nil {
		return nil, err
	}
	convs, err := s.threadConversations(ctx, threadID)
	if err != nil {
		return nil, err
	}
	out := &ThreadProfiles{Assigned: m.Assigned(threadID), Profiles: []string{}, Claims: []Claim{}, Excluded: []string{}}
	for _, c := range convs {
		for _, p := range m.Of(c) {
			out.Profiles = appendUnique(out.Profiles, p)
		}
		for _, cl := range m.Claims(c, false) {
			merged := false
			for i := range out.Claims {
				if out.Claims[i].ProfileID == cl.ProfileID {
					out.Claims[i].ByAccount = out.Claims[i].ByAccount || cl.ByAccount
					out.Claims[i].ByPerson = out.Claims[i].ByPerson || cl.ByPerson
					out.Claims[i].ByRepo = out.Claims[i].ByRepo || cl.ByRepo
					merged = true
				}
			}
			if !merged {
				out.Claims = append(out.Claims, cl)
			}
		}
	}
	for _, id := range m.Order {
		if m.Excluded(threadID, id) {
			out.Excluded = append(out.Excluded, id)
		}
	}
	sort.SliceStable(out.Profiles, func(i, j int) bool { return m.Rank(out.Profiles[i]) < m.Rank(out.Profiles[j]) })
	return out, nil
}

// threadConversations returns the conversations of a local thread.
func (s *Store) threadConversations(ctx context.Context, threadID string) ([]*Conversation, error) {
	kind, id, err := ParseThreadID(threadID)
	if err != nil {
		return nil, err
	}
	if kind == 'p' {
		return s.liteConversations(ctx, `c.thread_kind = 'person' AND c.thread_person_id = ?`, id)
	}
	return s.liteConversations(ctx, `c.id = ? OR c.thread_group_id = ?`, id, id)
}

// ---- helpers ----

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func oneOf(v string, options ...string) bool {
	for _, o := range options {
		if v == o {
			return true
		}
	}
	return false
}

// ParseClock reads "HH:MM" as minutes after midnight.
func ParseClock(v string) (int, error) {
	h, m, ok := strings.Cut(v, ":")
	if !ok {
		return 0, fmt.Errorf("invalid time %q", v)
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 24 || mm < 0 || mm > 59 || hh*60+mm > 24*60 {
		return 0, fmt.Errorf("invalid time %q", v)
	}
	return hh*60 + mm, nil
}

// ValidateWindows checks a schedule's days and times.
func ValidateWindows(ws []Window) error {
	for _, w := range ws {
		if len(w.Days) == 0 {
			return errors.New("a schedule window needs at least one day")
		}
		for _, d := range w.Days {
			if d < 1 || d > 7 {
				return fmt.Errorf("invalid day %d", d)
			}
		}
		if _, err := ParseClock(w.Start); err != nil {
			return err
		}
		if _, err := ParseClock(w.End); err != nil {
			return err
		}
	}
	return nil
}

// ProfileAccounts reports which accounts a profile's live network search may ask (directory.md
// "Live search"): a custom profile's member accounts; for Global, the accounts no custom profile
// claims. all is true for Everything (or ""), which asks every account.
func (s *Store) ProfileAccounts(ctx context.Context, profileID string) (accounts map[string]bool, all bool, err error) {
	if profileID == "" || profileID == EverythingProfile {
		return nil, true, nil
	}
	m, err := s.LoadMembership(ctx)
	if err != nil {
		return nil, false, err
	}
	accounts = map[string]bool{}
	if profileID == GlobalProfile {
		list, err := s.ListAccounts(ctx)
		if err != nil {
			return nil, false, err
		}
		for _, a := range list {
			if len(m.accounts[a.ID]) == 0 {
				accounts[a.ID] = true
			}
		}
		return accounts, false, nil
	}
	for id, profiles := range m.accounts {
		for _, p := range profiles {
			if p == profileID {
				accounts[id] = true
			}
		}
	}
	return accounts, false, nil
}
