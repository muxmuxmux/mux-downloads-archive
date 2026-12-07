package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"most/core/people"
	"most/core/sources/kdeconnect"
	"most/core/sources/localsend"
	"most/core/store"
)

type nearbyContactProfile struct {
	ConversationID int64  `json:"conversation_id"`
	Network        string `json:"network"`
	Trusted        bool   `json:"trusted"`
	IdentityID     int64  `json:"identity_id"`
	PersonID       int64  `json:"person_id"`
	Name           string `json:"name"`
	DeviceType     string `json:"device_type,omitempty"`
	Fingerprint    string `json:"fingerprint"`
	MarkedSelf     bool   `json:"marked_self"`
	ref            people.Ref
}

func (c *Core) readNearbyContactProfile(ctx context.Context, conversationID int64, profileID string, includeUntrusted bool) (*nearbyContactProfile, error) {
	conv, err := c.reads.GetConversation(ctx, conversationID)
	if err != nil || conv == nil || conv.Kind != "dm" ||
		(conv.Network != kdeconnect.Network && conv.Network != localsend.Network) {
		return nil, err
	}
	if profileID != "" && profileID != store.EverythingProfile {
		membership, err := c.reads.LoadMembership(ctx)
		if err != nil || !membership.In(conv, profileID) {
			return nil, err
		}
	}
	ids, err := c.reads.ConversationIdentities(ctx, conv.ID)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		identity, err := c.reads.GetIdentity(ctx, id)
		if err != nil {
			return nil, err
		}
		if identity == nil || identity.Network != conv.Network {
			continue
		}
		ref := people.Ref{Network: identity.Network, NativeID: identity.NativeID}
		out := nearbyContactProfile{ConversationID: conv.ID, Network: conv.Network, IdentityID: id, Name: identity.DisplayName, ref: ref}
		if conv.Network == kdeconnect.Network {
			device, err := c.kdeConnectContact(ctx, id, identity.NativeID, profileID)
			if err != nil {
				return nil, err
			}
			in := kdeconnect.Inbox{AccountID: conv.AccountID}
			deviceID, _, _ := strings.Cut(identity.NativeID, "/")
			if in.ConversationID(deviceID) != conv.NativeID {
				continue
			}
			out.Trusted = device != nil
			if device != nil {
				out.Name, out.DeviceType, out.Fingerprint = device.Name, device.Type, device.Fingerprint
			} else {
				keys, err := c.reads.IdentityKeys(ctx, id)
				if err != nil {
					return nil, err
				}
				for _, key := range keys {
					if key[0] == kdeconnect.Network {
						out.Fingerprint = key[1]
						break
					}
				}
			}
		} else {
			in := localsend.Inbox{AccountID: conv.AccountID}
			if in.ConversationID(identity.NativeID) != conv.NativeID {
				continue
			}
			name, trusted, err := c.nearbyContactAlias(ctx, id, ref, profileID)
			if err != nil {
				return nil, err
			}
			out.Trusted, out.Fingerprint = trusted, identity.NativeID
			if trusted {
				out.Name = name
			}
		}
		if out.DeviceType == "" {
			out.DeviceType, err = c.reads.IdentityDeviceType(ctx, id)
			if err != nil {
				return nil, err
			}
		}
		if !out.Trusted && !includeUntrusted {
			continue
		}
		out.PersonID, _, _, err = c.reads.PersonOfIdentity(ctx, id)
		if err != nil {
			return nil, err
		}
		err = c.reads.DB.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM most_self_identity WHERE network = ? AND native_id = ? AND state = ?
		)`, identity.Network, identity.NativeID, people.SelfMine).Scan(&out.MarkedSelf)
		return &out, err
	}
	return nil, nil
}

func (c *Core) nearbyContactProfiles(ctx context.Context, personID int64, profileID string) ([]*nearbyContactProfile, error) {
	rows, err := c.reads.DB.QueryContext(ctx, `SELECT DISTINCT c.id
		FROM most_person_identity pi
		JOIN most_conversation_identity ci ON ci.identity_id = pi.identity_id
		JOIN most_conversation c ON c.id = ci.conversation_id
		JOIN most_account a ON a.id = c.account_id
		WHERE pi.person_id = ? AND c.kind = 'dm' AND a.network IN ('kdeconnect', 'localsend')
		ORDER BY c.id`, personID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []*nearbyContactProfile{}
	for _, id := range ids {
		device, err := c.readNearbyContactProfile(ctx, id, profileID, true)
		if err != nil {
			return nil, err
		}
		if device != nil && device.PersonID == personID {
			out = append(out, device)
		}
	}
	return out, nil
}

func (c *Core) handleNearbyContactProfile(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	p, err := parse[struct {
		ConversationID   int64  `json:"conversation_id"`
		ProfileID        string `json:"profile_id"`
		IdentityID       int64  `json:"identity_id"`
		PersonID         int64  `json:"person_id"`
		IncludeUntrusted bool   `json:"include_untrusted"`
		Fingerprint      string `json:"fingerprint"`
		Mine             *bool  `json:"mine"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if method == "nearby.contact_profiles" {
		return c.nearbyContactProfiles(ctx, p.PersonID, p.ProfileID)
	}
	unmark := method == "nearby.contact_self" && p.Mine != nil && !*p.Mine
	peer, err := c.readNearbyContactProfile(ctx, p.ConversationID, p.ProfileID,
		(method == "nearby.contact_profile" && p.IncludeUntrusted) || unmark)
	if err != nil || method == "nearby.contact_profile" {
		return peer, err
	}
	if peer == nil || peer.IdentityID != p.IdentityID || (!peer.Trusted && !(unmark && peer.MarkedSelf)) {
		return nil, errors.New("This device is no longer available in this profile")
	}
	if method == "nearby.contact_unpair" {
		if peer.Network != kdeconnect.Network || p.Fingerprint != peer.Fingerprint {
			return nil, errors.New("The original device is no longer paired")
		}
		node, _ := c.kdeconnectNode()
		if node == nil {
			return nil, errors.New("Turn on KDE Connect to unpair this device")
		}
		deviceID, _, _ := strings.Cut(peer.ref.NativeID, "/")
		return nil, node.UnpairFingerprint(deviceID, peer.Fingerprint)
	}
	if p.Mine == nil {
		return nil, errors.New("Device ownership is required")
	}
	if peer.MarkedSelf == *p.Mine {
		return peer, nil
	}
	state := ""
	if *p.Mine {
		state = people.SelfMine
	}
	change, err := c.people.MarkSelfRef(ctx, peer.ref, state)
	if err != nil {
		return nil, err
	}
	c.selfChanged(change)
	return c.readNearbyContactProfile(ctx, p.ConversationID, p.ProfileID, unmark)
}
