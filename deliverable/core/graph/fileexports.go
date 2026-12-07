package graph

import (
	"context"
	"strings"
	"time"

	"most/core/store"
)

// fileExportFacts resolves facts from the person's current file-import identities. Their evidence
// lives with the import so replacing or forgetting it also removes the facts.
func (g *Graph) fileExportFacts(ctx context.Context, personID int64, accounts map[string]bool) ([]Fact, error) {
	if !g.SourceOn(ctx, SourceFileExports) {
		return nil, nil
	}
	rows, err := g.main.QueryContext(ctx, `
		SELECT i.network, COALESCE(json_extract(i.extra, '$.export_date'), ''),
			COALESCE(json_extract(i.extra, '$.export_company'), ''),
			COALESCE(json_extract(i.extra, '$.export_position'), ''),
			COALESCE(json_extract(i.extra, '$.export_followed_on'), ''),
			COALESCE(json_extract(i.extra, '$.export_following_on'), ''), s.last_seen, s.account_id
		FROM most_person_identity pi
		JOIN most_identity i ON i.id = pi.identity_id
		JOIN most_identity_source s ON s.identity_id = i.id AND s.origin = 'directory'
		WHERE pi.person_id = ? AND (i.network IN (?, ?, ?) OR (i.network = 'linkedin' AND i.native_id LIKE 'owner/%'))
		ORDER BY s.last_seen DESC, i.id`, personID, store.FacebookExportNetwork, store.LinkedInExportNetwork, store.InstagramExportNetwork)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Fact
	index := map[[2]string]int{}
	add := func(predicate, label, value string, ev Evidence) {
		key := [2]string{label, value}
		if i, ok := index[key]; ok {
			out[i].Sources = append(out[i].Sources, ev)
			return
		}
		index[key] = len(out)
		out = append(out, Fact{Predicate: predicate, Label: label, Text: value, Sources: []Evidence{ev}})
	}
	for rows.Next() {
		var network, date, org, title, followedOn, followingOn, account string
		var observed int64
		if err := rows.Scan(&network, &date, &org, &title, &followedOn, &followingOn, &observed, &account); err != nil {
			return nil, err
		}
		if accounts != nil && !accounts[strings.TrimPrefix(account, "file-import/")] {
			continue
		}
		if network == store.InstagramExportNetwork {
			ev := Evidence{Source: SourceFileExports, Label: "Instagram followers and following export", TS: observed}
			if day, err := time.Parse(time.DateOnly, followedOn); err == nil {
				add(PredConnectedSince, "Follows you on Instagram since", day.Format("2 Jan 2006"), ev)
			}
			if day, err := time.Parse(time.DateOnly, followingOn); err == nil {
				add(PredConnectedSince, "You follow on Instagram since", day.Format("2 Jan 2006"), ev)
			}
			continue
		}
		label, source := "Connected on LinkedIn since", "LinkedIn connections export"
		if network == store.FacebookExportNetwork {
			label, source = "Facebook friend since", "Facebook friends export"
		}
		ev := Evidence{Source: SourceFileExports, Label: source, TS: observed}
		if day, err := time.Parse(time.DateOnly, date); err == nil {
			add(PredConnectedSince, label, day.Format("2 Jan 2006"), ev)
		}
		if org != "" || title != "" {
			value := org + title
			if org != "" && title != "" {
				value = title + " at " + org
			}
			add(PredWorksAt, "Work", value, ev)
		}
	}
	return out, rows.Err()
}
