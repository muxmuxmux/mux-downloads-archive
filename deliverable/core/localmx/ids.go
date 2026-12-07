package localmx

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"

	"go.mau.fi/util/random"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"
)

// ServerName is the fake homeserver name used in every Matrix ID localmx makes up.
const ServerName = "most.local"

// OwnerMXID is the device owner, the only real user of every bridge.
const OwnerMXID = id.UserID("@owner:" + ServerName)

// AccountID is the most_account ID of a bridgev2 user login.
func AccountID(bridgeID string, loginID networkid.UserLoginID) string {
	return bridgeID + ":" + string(loginID)
}

var b64 = base64.RawURLEncoding

// RoomIDFor encodes a portal key into a room ID, so CreateRoom can tell which bridge and login a room
// belongs to without calling back into bridgev2.
func RoomIDFor(bridgeID string, key networkid.PortalKey) id.RoomID {
	return id.RoomID(fmt.Sprintf("!%s.%s.%s:%s", bridgeID, b64.EncodeToString([]byte(key.ID)), b64.EncodeToString([]byte(key.Receiver)), ServerName))
}

// ParseRoomID reverses RoomIDFor.
func ParseRoomID(roomID id.RoomID) (bridgeID string, key networkid.PortalKey, ok bool) {
	s := string(roomID)
	if !strings.HasPrefix(s, "!") || !strings.HasSuffix(s, ":"+ServerName) {
		return "", key, false
	}
	parts := strings.Split(strings.TrimSuffix(s[1:], ":"+ServerName), ".")
	if len(parts) != 3 {
		return "", key, false
	}
	portalID, err1 := b64.DecodeString(parts[1])
	receiver, err2 := b64.DecodeString(parts[2])
	if err1 != nil || err2 != nil {
		return "", key, false
	}
	return parts[0], networkid.PortalKey{ID: networkid.PortalID(portalID), Receiver: networkid.UserLoginID(receiver)}, true
}

// GhostMXID is the Matrix ID of a remote user on one bridge.
func GhostMXID(bridgeID string, userID networkid.UserID) id.UserID {
	return id.UserID("@" + bridgeID + "_" + id.EncodeUserLocalpart(string(userID)) + ":" + ServerName)
}

// ParseGhostMXID reverses GhostMXID for one bridge.
func ParseGhostMXID(bridgeID string, mxid id.UserID) (networkid.UserID, bool) {
	s := string(mxid)
	prefix := "@" + bridgeID + "_"
	if !strings.HasPrefix(s, prefix) || !strings.HasSuffix(s, ":"+ServerName) {
		return "", false
	}
	decoded, err := id.DecodeUserLocalpart(strings.TrimSuffix(strings.TrimPrefix(s, prefix), ":"+ServerName))
	if err != nil {
		return "", false
	}
	return networkid.UserID(decoded), true
}

// BotMXID is the bridge bot of one bridge.
func BotMXID(bridgeID string) id.UserID {
	return id.UserID("@" + bridgeID + "bot:" + ServerName)
}

func hashID(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return b64.EncodeToString(h.Sum(nil))
}

// DeterministicEventID is stable for one remote message part, so re-delivered messages dedupe.
func DeterministicEventID(roomID id.RoomID, key networkid.PortalKey, msgID networkid.MessageID, partID networkid.PartID) id.EventID {
	return id.EventID("$" + hashID(string(roomID), string(key.ID), string(key.Receiver), string(msgID), string(partID)) + ":" + ServerName)
}

// RandomEventID is used for events that have no stable remote identity.
func RandomEventID() id.EventID {
	return id.EventID("$" + b64.EncodeToString(random.Bytes(24)) + ":" + ServerName)
}
