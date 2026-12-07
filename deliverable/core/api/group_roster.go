package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/store"
)

type groupRoster struct {
	Members    []groupRosterMember `json:"members"`
	Incomplete bool                `json:"incomplete,omitempty"`
	peerState  bool
	unknown    int
}

type groupRosterMember struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Avatar       string `json:"avatar,omitempty"`
	Person       int64  `json:"person_id,omitempty"`
	Self         bool   `json:"is_self,omitempty"`
	selfLinked   bool
	fromLID      bool
	native       string
	joinedNative string
	handle       string
}

type whatsappMemberState struct {
	native, name, avatar, handle string
	person                       int64
	selfLinked                   bool
}

// whatsappGroupRoster reads the network's latest saved membership state. One contact can
// represent multiple real recipients in the same room. Only a WhatsApp PN/LID pairing can
// collapse two addresses for this purpose.
func (c *Core) whatsappGroupRoster(conv *store.Conversation) (*groupRoster, error) {
	rows, err := c.Store.DB.QueryContext(c.ctx, `
		SELECT st.state_key, st.content, COALESCE(i.display_name, ''), COALESCE(i.avatar, ''),
			COALESCE(p.id, 0), COALESCE(p.is_self, 0),
			COALESCE(CASE WHEN json_valid(i.extra) THEN json_extract(i.extra, '$.handle') END, '')
		FROM most_mx_state st LEFT JOIN most_identity i ON i.mxid = st.state_key AND i.network = 'whatsapp'
		LEFT JOIN most_person p ON p.id = (
			SELECT MIN(pi.person_id) FROM most_person_identity pi WHERE pi.identity_id = i.id HAVING COUNT(*) = 1)
		WHERE st.room_id = ? AND st.type = ? ORDER BY st.state_key`, conv.NativeID, event.StateMember.Type)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known, joinedOwner := false, false
	roster := &groupRoster{Members: []groupRosterMember{}}
	var states []whatsappMemberState
	var observed []string
	var lids []any
	for rows.Next() {
		var key, content string
		var s whatsappMemberState
		if err = rows.Scan(&key, &content, &s.name, &s.avatar, &s.person, &s.selfLinked, &s.handle); err != nil {
			return nil, err
		}
		if key == localmx.BotMXID("whatsapp").String() {
			continue
		}
		native, ghost := localmx.ParseGhostMXID("whatsapp", id.UserID(key))
		owner := key == localmx.OwnerMXID.String()
		var m event.MemberEventContent
		if json.Unmarshal([]byte(content), &m) != nil || m.Membership == "" {
			roster.unknown++
			continue
		}
		if !ghost && !owner {
			if m.Membership == event.MembershipJoin {
				roster.unknown++
			}
			continue
		}
		known = true
		if ghost {
			s.native = string(native)
			observed = append(observed, s.native)
			if lid, ok := strings.CutPrefix(s.native, "lid-"); ok {
				lids = append(lids, lid)
			}
		}
		if m.Membership != event.MembershipJoin {
			continue
		}
		if owner {
			joinedOwner = true
			continue
		}
		if s.name == "" {
			s.name = m.Displayname
		}
		if s.avatar == "" && strings.HasPrefix(string(m.AvatarURL), "mxc://most.local/") {
			s.avatar = string(m.AvatarURL)
		}
		states = append(states, s)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if !known {
		return nil, nil
	}
	login, _ := strings.CutPrefix(conv.AccountID, "whatsapp:")
	aliases, err := c.whatsappRosterAliases(login, lids)
	if err != nil {
		return nil, err
	}
	normalize := func(native string) string {
		if lid, ok := strings.CutPrefix(native, "lid-"); ok && aliases[lid] != "" {
			return aliases[lid]
		}
		return native
	}
	for _, native := range observed {
		roster.peerState = roster.peerState || normalize(native) != login
	}
	index := map[string]int{}
	for _, state := range states {
		native := normalize(state.native)
		fromLID := strings.HasPrefix(state.native, "lid-")
		if login != "" && native == login {
			joinedOwner = true
			continue
		}
		seat := groupRosterMember{ID: fmt.Sprintf("%x", sha256.Sum256([]byte("whatsapp/"+native))),
			native: native, joinedNative: state.native, Name: state.name, Avatar: state.avatar, Person: state.person, selfLinked: state.selfLinked, fromLID: fromLID, handle: state.handle}
		if n, ok := index[native]; ok {
			// A real LID row is the current WhatsApp address when its verified phone alias also
			// remains joined. Keep its own contact information, or the known alias if unresolved.
			old := &roster.Members[n]
			if old.Person == 0 && seat.Person != 0 || seat.fromLID && !old.fromLID && (seat.Person != 0 || old.Person == 0) {
				if old.fromLID {
					seat.joinedNative = old.joinedNative
					seat.handle = old.handle
				}
				*old = seat
			} else if seat.fromLID && !old.fromLID {
				old.joinedNative = seat.joinedNative
				old.handle = seat.handle
			}
			continue
		}
		index[native] = len(roster.Members)
		roster.Members = append(roster.Members, seat)
	}
	if joinedOwner {
		roster.Members = append(roster.Members, groupRosterMember{ID: "owner", Name: "You", Self: true})
	}
	roster.Incomplete = roster.unknown > 0 || !roster.peerState
	slices.SortStableFunc(roster.Members, func(a, b groupRosterMember) int {
		if a.Self != b.Self {
			if a.Self {
				return -1
			}
			return 1
		}
		if n := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
	return roster, nil
}

func (c *Core) whatsappRosterAliases(login string, lids []any) (map[string]string, error) {
	aliases := map[string]string{}
	if len(lids) == 0 {
		return aliases, nil
	}
	var haveMap, haveDevice bool
	if err := c.Store.DB.QueryRowContext(c.ctx, `SELECT
		EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'whatsmeow_lid_map'),
		EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'whatsmeow_device')`).Scan(&haveMap, &haveDevice); err != nil {
		return nil, err
	}
	if haveMap {
		for chunk := range slices.Chunk(lids, 400) {
			marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			rows, err := c.Store.DB.QueryContext(c.ctx, `SELECT lid, pn FROM whatsmeow_lid_map WHERE lid IN (`+marks+`)`, chunk...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var lid, pn string
				if err = rows.Scan(&lid, &pn); err != nil {
					rows.Close()
					return nil, err
				}
				aliases[lid] = pn
			}
			rows.Close()
			if err = rows.Err(); err != nil {
				return nil, err
			}
		}
	}
	if !haveDevice || login == "" {
		return aliases, nil
	}
	// Only a complete device pair can identify an alias for the login.
	rows, err := c.Store.DB.QueryContext(c.ctx, `
		SELECT jid, lid FROM whatsmeow_device WHERE jid IS NOT NULL AND lid IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var rawPN, rawLID string
		if err = rows.Scan(&rawPN, &rawLID); err != nil {
			return nil, err
		}
		pn, pErr := types.ParseJID(rawPN)
		lid, lErr := types.ParseJID(rawLID)
		if pErr == nil && lErr == nil && pn.User == login && pn.Server == types.DefaultUserServer &&
			lid.User != "" && lid.Server == types.HiddenUserServer {
			aliases[lid.User] = login
		}
	}
	return aliases, rows.Err()
}
