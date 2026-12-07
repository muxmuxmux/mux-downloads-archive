package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"most/core/graph"
	"most/core/store"
)

// graphNetworkAccounts enriches the response copy with exact account memberships for the Graph rail.
func (c *Core) graphNetworkAccounts(ctx context.Context, result *graph.NetworkResult, profileID string) error {
	profile, all, err := c.reads.ProfileAccounts(ctx, profileID)
	if err != nil {
		return err
	}
	accounts, err := c.reads.ListAccounts(ctx)
	if err != nil {
		return err
	}
	ownerBySource := make(map[string]string, 2*len(accounts))
	for _, account := range accounts {
		if (all || profile[account.ID]) && account.State != "UNCONFIGURED" {
			ownerBySource[account.ID] = account.ID
			ownerBySource[store.FileImportAccountID(account.ID)] = account.ID
		}
	}
	if len(ownerBySource) == 0 {
		return nil
	}

	ids := make([]int64, 0, len(result.Nodes))
	index := make(map[int64]int, len(result.Nodes))
	for i, node := range result.Nodes {
		ids = append(ids, node.Person.ID)
		index[node.Person.ID] = i
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := c.reads.DB.QueryContext(ctx, `
		SELECT DISTINCT pi.person_id, src.account_id
		FROM json_each(?) ids
		JOIN most_person_identity pi ON pi.person_id = ids.value
	JOIN most_identity i ON i.id = pi.identity_id
		JOIN most_identity_source src ON src.identity_id = pi.identity_id
		WHERE src.origin IN ('chat', 'directory', 'card', 'email')
	AND (src.origin <> 'directory' OR (i.network <> 'github' AND src.relation IN ('friend','connection','contact','address_book','photo')))
	`, string(raw))
	if err != nil {
		return err
	}
	defer rows.Close()

	used := make(map[string]bool)
	for rows.Next() {
		var personID int64
		var source string
		if err := rows.Scan(&personID, &source); err != nil {
			return err
		}
		if owner := ownerBySource[source]; owner != "" {
			node := &result.Nodes[index[personID]]
			if !slices.Contains(node.AccountIDs, owner) {
				node.AccountIDs = append(node.AccountIDs, owner)
			}
			used[owner] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if c.graph.SourceOn(ctx, graph.SourceGitHub) {
		peers, err := c.reads.GitHubDiscussionParticipantsInProfile(ctx, profileID)
		if err != nil {
			return err
		}
		for _, peer := range peers {
			if at, ok := index[peer.PersonID]; ok && ownerBySource[peer.AccountID] != "" {
				node := &result.Nodes[at]
				if !slices.Contains(node.AccountIDs, peer.AccountID) {
					node.AccountIDs = append(node.AccountIDs, peer.AccountID)
				}
				used[peer.AccountID] = true
			}
		}
	}
	for i := range result.Nodes {
		slices.Sort(result.Nodes[i].AccountIDs)
	}
	for _, account := range accounts {
		if used[account.ID] {
			name := strings.TrimSpace(accountPrefsIn(ctx, c.reads, account.ID).Label)
			if name == "" {
				name = strings.TrimSpace(account.RemoteName)
			}
			result.Accounts = append(result.Accounts, graph.NetworkAccount{
				ID: account.ID, Network: account.Network, Name: name,
			})
		}
	}
	return nil
}
