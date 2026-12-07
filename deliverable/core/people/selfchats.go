package people

import (
	"context"
	"database/sql"

	"go.mau.fi/whatsmeow/types"
)

// ownDirectChats reads the connector's exact DM peer and receiver. Some self rooms omit the
// account's own member from saved room membership.
func ownDirectChats(ctx context.Context, db *sql.DB) (map[int64]bool, error) {
	return ownDirectChatsFor(ctx, db, 0)
}

// IsOwnDirectChat checks one exact bridge self route for a reviewed send.
func IsOwnDirectChat(ctx context.Context, db *sql.DB, conversationID int64) (bool, error) {
	chats, err := ownDirectChatsFor(ctx, db, conversationID)
	return chats[conversationID], err
}

func ownDirectChatsFor(ctx context.Context, db *sql.DB, conversationID int64) (map[int64]bool, error) {
	havePortals, err := tableExists(ctx, db, "portal")
	if err != nil || !havePortals {
		return nil, err
	}
	lids, err := ownWhatsAppLIDs(ctx, db)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT c.id, a.network, a.login_id, p.id, COALESCE(p.other_user_id, '')
		FROM most_conversation c JOIN most_account a ON a.id = c.account_id
		JOIN portal p ON p.mxid = c.native_id AND p.bridge_id = a.bridge_id AND p.receiver = a.login_id
		WHERE c.kind = 'dm' AND p.room_type = 'dm' AND a.login_id <> ''
			AND COALESCE(p.relay_login_id, '') = '' AND (? = 0 OR c.id = ?)`, conversationID, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		var network, login, portal, peer string
		if err = rows.Scan(&id, &network, &login, &portal, &peer); err != nil {
			return nil, err
		}
		switch network {
		case "whatsapp":
			out[id] = portal == types.NewJID(login, types.DefaultUserServer).String() || lids[login] != "" && lids[login] == portal
		case "telegram":
			out[id] = portal == "user:"+login
		case "signal":
			out[id] = portal == login
		default:
			out[id] = peer == login
		}
	}
	return out, rows.Err()
}

func tableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var ok bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?)`, name).Scan(&ok)
	return ok, err
}

func ownWhatsAppLIDs(ctx context.Context, db *sql.DB) (map[string]string, error) {
	exists, err := tableExists(ctx, db, "whatsmeow_device")
	if err != nil || !exists {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT jid, lid FROM whatsmeow_device WHERE lid <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var owner, remote string
		if err = rows.Scan(&owner, &remote); err != nil {
			return nil, err
		}
		phone, phoneErr := types.ParseJID(owner)
		lid, lidErr := types.ParseJID(remote)
		if phoneErr != nil || lidErr != nil || phone.Server != types.DefaultUserServer ||
			lid.Server != types.HiddenUserServer || phone.User == "" || lid.User == "" {
			continue
		}
		key := lid.ToNonAD().String()
		if previous, seen := out[phone.User]; seen && previous != key {
			// Conflicting credentials cannot establish the account's LID.
			out[phone.User] = ""
		} else {
			out[phone.User] = key
		}
	}
	return out, rows.Err()
}
