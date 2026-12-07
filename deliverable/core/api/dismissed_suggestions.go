package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"most/core/people"
	"most/core/store"
)

type dismissedCandidate struct {
	ID           int64                 `json:"id,omitempty"`
	Name         string                `json:"name,omitempty"`
	Network      string                `json:"network,omitempty"`
	AccountID    string                `json:"account_id,omitempty"`
	Person       *people.PersonSummary `json:"person,omitempty"`
	Detail       *people.MemberDetail  `json:"detail,omitempty"`
	Conversation *store.Conversation   `json:"conversation,omitempty"`
}

type dismissedSuggestion struct {
	ID         string               `json:"id"`
	At         int64                `json:"at"`
	Group      bool                 `json:"group"`
	CanMerge   bool                 `json:"can_merge"`
	Candidates []dismissedCandidate `json:"candidates"`
}

type dismissedSuggestionsPage struct {
	Rows       []dismissedSuggestion `json:"rows"`
	NextOffset int                   `json:"next_offset,omitempty"`
}

// Dismissals are kept in the merge operation log. Resolve each recorded side using local data.
func (c *Core) dismissedSuggestions(ctx context.Context, profileID string, offset int) (dismissedSuggestionsPage, error) {
	out := dismissedSuggestionsPage{Rows: []dismissedSuggestion{}}
	if offset < 0 {
		return out, errors.New("Invalid dismissed suggestions page")
	}
	var profileConvs map[int64]bool
	if profileID != "" && profileID != store.EverythingProfile {
		var err error
		profileConvs, _, err = c.reads.ProfileScope(ctx, profileID)
		if err != nil {
			return out, err
		}
	}

	const pageSize = 60
	rows, err := c.reads.DB.QueryContext(ctx, `
		SELECT op_id, ts, kind, args FROM most_merge_op WHERE kind IN (?, ?)
		ORDER BY ts DESC, op_id DESC LIMIT ? OFFSET ?`, people.OpDismiss, people.OpGroupDismiss, pageSize+1, offset)
	if err != nil {
		return out, err
	}
	var operations []people.Op
	rawCount := 0
	for rows.Next() {
		rawCount++
		if rawCount > pageSize {
			out.NextOffset = offset + pageSize
			break
		}
		var op people.Op
		var raw string
		if err = rows.Scan(&op.ID, &op.TS, &op.Kind, &raw); err != nil {
			rows.Close()
			return out, err
		}
		if json.Unmarshal([]byte(raw), &op.Args) == nil {
			operations = append(operations, op)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}

	contacts := map[people.Ref]dismissedCandidate{}
	groups := map[string]dismissedCandidate{}
	var personIDs []int64
	for _, op := range operations {
		row := dismissedSuggestion{ID: op.ID, At: op.TS, Group: op.Kind == people.OpGroupDismiss}
		if row.Group {
			if len(op.Args.Conversations) != 2 {
				continue
			}
			for _, native := range op.Args.Conversations {
				candidate, cached := groups[native]
				if !cached {
					candidate, err = c.dismissedGroup(ctx, native)
					if err != nil {
						return out, err
					}
					groups[native] = candidate
				}
				if profileConvs != nil && !profileConvs[candidate.ID] {
					break
				}
				row.Candidates = append(row.Candidates, candidate)
			}
			if len(row.Candidates) != 2 {
				continue
			}
		} else {
			if len(op.Args.A) == 0 || len(op.Args.B) == 0 {
				continue
			}
			for _, side := range [][]people.Ref{op.Args.A, op.Args.B} {
				var candidate dismissedCandidate
				for _, ref := range side {
					if ref.Network == store.LinkedInExportNetwork && strings.HasPrefix(ref.NativeID, "owner/") {
						ref.Network = "linkedin"
					}
					current, cached := contacts[ref]
					if !cached {
						current, err = c.dismissedContact(ctx, ref)
						if err != nil {
							return out, err
						}
						contacts[ref] = current
					}
					if current.ID != 0 || current.Name != "" {
						candidate = current
						break
					}
				}
				row.Candidates = append(row.Candidates, candidate)
			}
		}
		a, b := row.Candidates[0], row.Candidates[1]
		if a.ID != 0 && a.ID == b.ID {
			continue
		}
		row.CanMerge = a.ID != 0 && b.ID != 0
		if row.Group && row.CanMerge {
			ac, bc := a.Conversation, b.Conversation
			if ac.ThreadGroupID != nil && bc.ThreadGroupID != nil && *ac.ThreadGroupID == *bc.ThreadGroupID {
				continue
			}
			row.CanMerge = ac.ThreadGroupID == nil && bc.ThreadGroupID == nil &&
				ac.Kind == "group" && bc.Kind == "group" && ac.ThreadKind == "group" && bc.ThreadKind == "group"
		} else if !row.Group {
			for _, candidate := range row.Candidates {
				if candidate.ID != 0 {
					personIDs = append(personIDs, candidate.ID)
				}
			}
		}
		out.Rows = append(out.Rows, row)
	}
	summaries, err := c.people.Summaries(ctx, personIDs)
	if err != nil {
		return out, err
	}
	details, err := c.people.MemberDetails(ctx, summaries)
	if err != nil {
		return out, err
	}
	for i := range out.Rows {
		row := &out.Rows[i]
		if !row.Group {
			for i := range row.Candidates {
				candidate := &row.Candidates[i]
				candidate.Person = summaries[candidate.ID]
				candidate.Detail = details[candidate.ID]
				row.CanMerge = row.CanMerge && candidate.Person != nil
			}
		}
	}
	return out, nil
}

func (c *Core) dismissedContact(ctx context.Context, ref people.Ref) (dismissedCandidate, error) {
	var candidate dismissedCandidate
	err := c.reads.DB.QueryRowContext(ctx, `
		SELECT COALESCE(p.id,0), COALESCE(NULLIF(i.display_name,''),p.display_name,''),i.network
		FROM most_identity i
		LEFT JOIN most_person_identity pi ON pi.identity_id=i.id
		LEFT JOIN most_person p ON p.id=pi.person_id
		WHERE i.network=? AND i.native_id=?`, ref.Network, ref.NativeID).
		Scan(&candidate.ID, &candidate.Name, &candidate.Network)
	if errors.Is(err, sql.ErrNoRows) {
		return dismissedCandidate{}, nil
	}
	return candidate, err
}

func (c *Core) dismissedGroup(ctx context.Context, native string) (dismissedCandidate, error) {
	id, _, err := c.reads.ConversationIDByNativeID(ctx, native)
	if id == 0 || err != nil {
		return dismissedCandidate{}, err
	}
	group, err := c.reads.GetConversation(ctx, id)
	if err != nil || group == nil {
		return dismissedCandidate{}, err
	}
	return dismissedCandidate{ID: id, Name: group.Title, Network: group.Network, AccountID: group.AccountID, Conversation: group}, nil
}

func (c *Core) mergeDismissedGroups(ctx context.Context, id, profileID string, conversationIDs []int64) error {
	if len(conversationIDs) != 2 || conversationIDs[0] == conversationIDs[1] {
		return errGroupSuggestionChanged
	}
	var raw string
	err := c.reads.DB.QueryRowContext(ctx, `SELECT args FROM most_merge_op WHERE op_id=? AND kind=?`, id, people.OpGroupDismiss).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return errGroupSuggestionChanged
	}
	if err != nil {
		return err
	}
	var op people.OpArgs
	if err = json.Unmarshal([]byte(raw), &op); err != nil || len(op.Conversations) != 2 {
		return errGroupSuggestionChanged
	}
	if profileID != "" && profileID != store.EverythingProfile {
		scope, _, err := c.reads.ProfileScope(ctx, profileID)
		if err != nil {
			return err
		}
		if !scope[conversationIDs[0]] || !scope[conversationIDs[1]] {
			return errGroupSuggestionChanged
		}
	}
	_, change, err := c.people.MergeDismissedGroups(ctx, conversationIDs, op.Conversations)
	if err == nil {
		c.publishPeopleChange(change)
	}
	return err
}
