package store

import (
	"context"
	"encoding/json"

	"most/core/knowledge"
)

const confirmedDirectoryRelation = `('friend','connection','contact','address_book','photo')`

// BulkMailItem matches bulk classification saved with an email item (alias it).
const BulkMailItem = `(CASE WHEN json_valid(it.payload) THEN COALESCE(json_extract(it.payload, '$.bulk'), 0) ELSE 0 END = 1)`

// The Graph and the Map leave out stand-ins that are not people: the call log's one "Private
// number" for every withheld caller, and SMS sender IDs and short codes (a bank, a delivery
// service). Their threads stay in the inbox.

// graphSmallGroup is the largest conversation, counting the user, whose members are people the user
// chats with (people.md "Tiers and directory identities"); members seen only in bigger groups are
// strangers to the Graph and the Map. It matches people.smallGroupMembers.
const graphSmallGroup = 50

// GraphKnownPeople identifies default people for both Graph and Map. Observed identities remain
// queryable in Search even when they have no qualifying evidence for these views.
func (s *Store) GraphKnownPeople(ctx context.Context, profileID string, githubOn bool) (map[int64]bool, error) {
	accounts, all, err := s.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	var owners map[string]string
	if !all {
		owners, err = s.accountPeopleOwners(ctx, knowledge.AccountPeopleQuery{ProfileID: profileID}, nil)
		if err != nil {
			return nil, err
		}
	}
	rawOwners, err := json.Marshal(owners)
	if err != nil {
		return nil, err
	}
	rows, err := s.queryer().QueryContext(ctx, `WITH owners AS MATERIALIZED (SELECT key FROM json_each(?)),
		small AS MATERIALIZED (SELECT DISTINCT identity_id FROM most_conversation_identity WHERE conversation_id IN (
			SELECT conversation_id FROM most_conversation_identity
			WHERE conversation_id NOT IN (`+RosterUnboundedConversations+`)
			GROUP BY conversation_id HAVING COUNT(*) <= ?)),
		rsmall AS MATERIALIZED (SELECT DISTINCT identity_id FROM most_roster_member WHERE group_id IN (`+RosterSmallGroups+`))
		SELECT DISTINCT p.id FROM most_person p
		JOIN most_person_identity pi ON pi.person_id=p.id JOIN most_identity i ON i.id=pi.identity_id
		WHERE p.is_self=0 AND NOT (i.network='androidcalllog' AND i.native_id='private')
			AND NOT (i.network='androidsms' AND i.native_id LIKE 'sender:%')
			AND ((? AND i.network IN ('androidcontacts','maccontacts','qrcontacts','gphotos'))
			OR EXISTS (SELECT 1 FROM most_identity_source src WHERE src.identity_id=i.id
				AND (? OR src.account_id IN (SELECT key FROM owners))
				AND ((i.network<>'github' AND src.origin='directory' AND src.relation IN `+confirmedDirectoryRelation+`)
				OR src.origin IN ('card','email') OR (i.network<>'github' AND src.origin='chat' AND p.tier IN ('engaged','card')
					AND i.id IN (SELECT identity_id FROM small))
				OR (src.origin='roster' AND i.id IN (SELECT identity_id FROM rsmall))))
			OR (? AND i.network<>'github' AND p.tier IN ('engaged','card') AND
				NOT EXISTS (SELECT 1 FROM most_identity_source src WHERE src.identity_id=i.id)
				AND (i.network NOT IN ('email','gmail','outlook','imap','pop3')
					OR NOT EXISTS (SELECT 1 FROM most_item_identity ii JOIN most_item it ON it.id=ii.item_id
						WHERE ii.identity_id=i.id AND it.kind='email' AND `+BulkMailItem+`)
					OR EXISTS (SELECT 1 FROM most_item_identity ii JOIN most_item it ON it.id=ii.item_id
						WHERE ii.identity_id=i.id AND NOT (it.kind='email' AND `+BulkMailItem+`)))))`, string(rawOwners), graphSmallGroup, graphSmallGroup, graphSmallGroup, all, all, all)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := make(map[int64]bool)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		known[id] = true
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var convs map[int64]bool
	if !all {
		var direct map[int64]bool
		convs, direct, err = s.ProfileScope(ctx, profileID)
		if err != nil {
			return nil, err
		}
		for id := range direct {
			known[id] = true
		}
	}
	if githubOn {
		participants, err := s.GitHubDiscussionParticipants(ctx, "", 0)
		if err != nil {
			return nil, err
		}
		for _, p := range participants {
			if p.PersonID != 0 && (all || accounts[p.AccountID] && convs[p.ConversationID]) {
				known[p.PersonID] = true
			}
		}
	}
	return known, nil
}
