package graph

import (
	"context"
	"maps"

	"most/core/store"
)

// withLinkedInImports adds account-owned Connections archive entries to the view of unlinked people.
func (g *Graph) withLinkedInImports(ctx context.Context, n *network, hidden map[string]bool, excluded map[int64]bool, profileID string) (*network, map[int64][]string, error) {
	accounts, all, err := store.New(g.main).ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, nil, err
	}
	rows, err := g.main.QueryContext(ctx, `SELECT DISTINCT pi.person_id, a.id
		FROM most_person_identity pi
		JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
		JOIN most_identity i ON i.id = pi.identity_id AND i.network = 'linkedin' AND i.native_id LIKE 'owner/%'
		JOIN most_identity_source s ON s.identity_id = i.id AND s.origin = 'directory' AND s.relation = 'connection'
		JOIN most_account a ON s.account_id = 'file-import/' || a.id AND a.network = 'linkedin'`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	owners := map[int64][]string{}
	var missing []int64
	for rows.Next() {
		var id int64
		var account string
		if err := rows.Scan(&id, &account); err != nil {
			return nil, nil, err
		}
		if excluded[id] || !all && !accounts[account] {
			continue
		}
		if n.persons[id] == nil && owners[id] == nil {
			missing = append(missing, id)
		}
		owners[id] = append(owners[id], account)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(missing) == 0 {
		return n, owners, nil
	}
	rows.Close()
	ps, err := g.loadPeople(ctx, missing, nil)
	if err != nil {
		return nil, nil, err
	}
	view := *n
	view.persons = maps.Clone(n.persons)
	for id, p := range ps.byID {
		if !p.self && !p.hidden(hidden) {
			view.persons[id] = p
		}
	}
	return &view, owners, nil
}
