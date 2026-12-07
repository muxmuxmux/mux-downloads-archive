package localmx

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/store"
)

const groupRosterProofType = "io.most.group_roster_proof"

// GroupRosterProofLimit bounds provider evidence accepted by exact group matching.
const GroupRosterProofLimit = 1024

type groupRosterProof struct {
	Account string `json:"account"`
	Digest  string `json:"digest"`
}

func rosterProofDigest(peers []string) string {
	if len(peers) < 2 || len(peers) > GroupRosterProofLimit {
		return ""
	}
	sorted := slices.Clone(peers)
	slices.Sort(sorted)
	for i, peer := range sorted {
		if peer == "" || i > 0 && sorted[i-1] == peer {
			return ""
		}
	}
	raw, _ := json.Marshal(sorted)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// SetGroupRosterProof records evidence from an already observed full provider roster.
// An empty peer list invalidates the previous proof. The store keeps only a digest.
func (c *Connector) SetGroupRosterProof(ctx context.Context, network string, key networkid.PortalKey, peers []string) error {
	room := RoomIDFor(network, key).String()
	digest := rosterProofDigest(peers)
	var result sql.Result
	var err error
	if digest == "" {
		result, err = c.Store.DB.ExecContext(ctx, `DELETE FROM most_mx_state WHERE room_id = ? AND type = ? AND state_key = ''`,
			room, groupRosterProofType)
	} else {
		raw, _ := json.Marshal(groupRosterProof{Account: network + ":" + string(key.Receiver), Digest: digest})
		result, err = c.Store.DB.ExecContext(ctx, `
			INSERT INTO most_mx_state (room_id, type, state_key, content, ts) VALUES (?, ?, '', ?, 0)
			ON CONFLICT (room_id, type, state_key) DO UPDATE SET content = excluded.content
			WHERE content <> excluded.content`, room, groupRosterProofType, string(raw))
	}
	if err != nil {
		return err
	}
	if changed, _ := result.RowsAffected(); changed > 0 && c.Sink != nil {
		if convID, _, err := c.Store.ConversationIDByNativeID(ctx, room); err == nil && convID != 0 {
			c.Sink.ConversationChanged(ctx, convID)
		}
	}
	return nil
}

// VerifiedGroupRoster matches the provider's exact saved roster to the current projection for
// the same account and room. Missing, invalidated, or changed evidence cannot verify a match.
func VerifiedGroupRoster(ctx context.Context, s *store.Store, room, account string, peers []string) (bool, error) {
	st, err := s.GetState(ctx, room, groupRosterProofType, "")
	if err != nil || st == nil {
		return false, err
	}
	var proof groupRosterProof
	if json.Unmarshal(st.Content, &proof) != nil || proof.Account != account || proof.Digest == "" {
		return false, nil
	}
	return proof.Digest == rosterProofDigest(peers), nil
}
