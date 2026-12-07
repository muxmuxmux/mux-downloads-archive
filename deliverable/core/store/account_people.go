package store

import (
	"context"
	"encoding/json"
	"slices"

	"most/core/knowledge"
)

// Match the exact account that supplied durable evidence, including the account's own imports.
const accountPeopleEvidence = `WITH evidence AS (
	SELECT owner.value AS account_id,pi.person_id,src.identity_id,
		src.account_id AS source_account_id,src.origin,src.relation
	FROM json_each(?) owner JOIN most_identity_source src ON src.account_id=owner.key
	JOIN most_person_identity pi ON pi.identity_id=src.identity_id JOIN most_person p ON p.id=pi.person_id
	WHERE p.is_self=0 AND src.origin IN ('chat','directory','card','email')
)`

// AccountPeople reads membership and full scoped counts before paging. No Graph data is needed.
func (s *Store) AccountPeople(ctx context.Context, p knowledge.AccountPeopleQuery) (knowledge.AccountPeoplePage, error) {
	page := knowledge.AccountPeoplePage{Accounts: []knowledge.AccountPeopleCount{}, People: []knowledge.AccountPerson{}}
	if p.AfterPersonID < 0 || p.Limit < 0 || p.Limit > 500 {
		return page, knowledge.ErrInvalidPage
	}
	if p.Limit == 0 {
		p.Limit = 100
	}
	snapshot, done, err := s.readSnapshot(ctx)
	if err != nil {
		return page, err
	}
	defer done()
	owners, err := snapshot.accountPeopleOwners(ctx, p, nil)
	if err != nil || len(owners) == 0 {
		return page, err
	}
	rawOwners, err := json.Marshal(owners)
	if err != nil {
		return page, err
	}
	q := snapshot.queryer()
	counts, err := q.QueryContext(ctx, accountPeopleEvidence+`
		SELECT account_id,COUNT(DISTINCT person_id) FROM evidence GROUP BY account_id
		UNION ALL SELECT '',COUNT(DISTINCT person_id) FROM evidence ORDER BY account_id`, string(rawOwners))
	if err != nil {
		return page, err
	}
	for counts.Next() {
		var count knowledge.AccountPeopleCount
		if err = counts.Scan(&count.AccountID, &count.People); err != nil {
			counts.Close()
			return page, err
		}
		if count.AccountID == "" {
			page.Total = count.People
		} else {
			page.Accounts = append(page.Accounts, count)
		}
	}
	if err = counts.Err(); err != nil {
		counts.Close()
		return page, err
	}
	if err = counts.Close(); err != nil {
		return page, err
	}
	rows, err := q.QueryContext(ctx, accountPeopleEvidence+`, page AS (
		SELECT DISTINCT person_id FROM evidence WHERE person_id>? ORDER BY person_id LIMIT ?
	) SELECT e.person_id,e.account_id,e.identity_id,e.source_account_id,e.origin,e.relation
	FROM page JOIN evidence e ON page.person_id=e.person_id
	ORDER BY e.person_id,e.account_id,e.identity_id,e.source_account_id,e.origin`, string(rawOwners), p.AfterPersonID, p.Limit+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var personID int64
		var evidence knowledge.AccountPersonEvidence
		if err = rows.Scan(&personID, &evidence.AccountID, &evidence.IdentityID, &evidence.SourceAccountID,
			&evidence.Origin, &evidence.Relation); err != nil {
			return page, err
		}
		if len(page.People) == 0 || page.People[len(page.People)-1].PersonID != personID {
			if len(page.People) == p.Limit {
				page.NextAfterPersonID = page.People[len(page.People)-1].PersonID
				break
			}
			page.People = append(page.People, knowledge.AccountPerson{PersonID: personID})
		}
		person := &page.People[len(page.People)-1]
		person.Evidence = append(person.Evidence, evidence)
	}
	return page, rows.Err()
}

func (s *Store) accountPeopleOwners(ctx context.Context, p knowledge.AccountPeopleQuery, excludedNetworks []string) (map[string]string, error) {
	profile, all, err := s.ProfileAccounts(ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	accounts, err := s.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	owners := make(map[string]string, len(accounts)*2)
	for _, account := range accounts {
		if account.State != "UNCONFIGURED" && (all || profile[account.ID]) && !slices.Contains(excludedNetworks, account.Network) &&
			(len(p.AccountIDs) == 0 || slices.Contains(p.AccountIDs, account.ID)) &&
			(len(p.Networks) == 0 || slices.Contains(p.Networks, account.Network)) {
			owners[account.ID] = account.ID
			owners[FileImportAccountID(account.ID)] = account.ID
		}
	}
	return owners, nil
}

func (s *Store) DirectoryPeople(ctx context.Context, query knowledge.DirectoryQuery) ([]knowledge.DirectoryPerson, error) {
	snapshot, done, err := s.readSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	owners, err := snapshot.accountPeopleOwners(ctx, knowledge.AccountPeopleQuery{ProfileID: query.ProfileID}, query.ExcludedNetworks)
	if err != nil || len(owners) == 0 {
		return nil, err
	}
	rawOwners, err := json.Marshal(owners)
	if err != nil {
		return nil, err
	}
	rows, err := snapshot.queryer().QueryContext(ctx, accountPeopleEvidence+`
		SELECT DISTINCT e.person_id,e.account_id FROM evidence e JOIN most_person p ON p.id=e.person_id
		WHERE e.origin='directory' AND p.tier='directory' AND e.relation IN `+confirmedDirectoryRelation+`
		ORDER BY e.person_id,e.account_id`, string(rawOwners))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []knowledge.DirectoryPerson
	for rows.Next() {
		var personID int64
		var accountID string
		if err = rows.Scan(&personID, &accountID); err != nil {
			return nil, err
		}
		if len(result) == 0 || result[len(result)-1].PersonID != personID {
			result = append(result, knowledge.DirectoryPerson{PersonID: personID})
		}
		person := &result[len(result)-1]
		person.AccountIDs = append(person.AccountIDs, accountID)
	}
	return result, rows.Err()
}
