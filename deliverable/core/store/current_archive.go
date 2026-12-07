package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"strings"
)

const currentArchiveSchema = `
CREATE TABLE IF NOT EXISTS most_current_archive (
	id TEXT PRIMARY KEY,
	profile_id TEXT NOT NULL,
	imported_ts INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS most_current_archive_profile_idx ON most_current_archive(profile_id, id);
CREATE TABLE IF NOT EXISTS most_current_archive_contact (
	id INTEGER PRIMARY KEY,
	archive_id TEXT NOT NULL REFERENCES most_current_archive(id) ON DELETE CASCADE,
	source_id INTEGER NOT NULL,
	name TEXT NOT NULL,
	UNIQUE (archive_id, source_id)
);
CREATE TABLE IF NOT EXISTS most_current_archive_identity (
	archive_id TEXT NOT NULL REFERENCES most_current_archive(id) ON DELETE CASCADE,
	source_id INTEGER NOT NULL,
	contact_id INTEGER NOT NULL REFERENCES most_current_archive_contact(id) ON DELETE CASCADE,
	network TEXT NOT NULL,
	native_id TEXT NOT NULL,
	name TEXT NOT NULL,
	fields TEXT NOT NULL,
	PRIMARY KEY (archive_id, source_id)
);
CREATE INDEX IF NOT EXISTS most_current_archive_identity_contact_idx ON most_current_archive_identity(contact_id);
CREATE TABLE IF NOT EXISTS most_current_archive_conversation (
	id INTEGER PRIMARY KEY,
	archive_id TEXT NOT NULL REFERENCES most_current_archive(id) ON DELETE CASCADE,
	source_id INTEGER NOT NULL,
	network TEXT NOT NULL,
	account_id TEXT NOT NULL,
	provider_id TEXT NOT NULL,
	native_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	title TEXT NOT NULL,
	UNIQUE (archive_id, source_id)
);
CREATE INDEX IF NOT EXISTS most_current_archive_conversation_native_idx
	ON most_current_archive_conversation(network, account_id, native_id);
CREATE TABLE IF NOT EXISTS most_current_archive_item (
	id INTEGER PRIMARY KEY,
	archive_id TEXT NOT NULL REFERENCES most_current_archive(id) ON DELETE CASCADE,
	source_id INTEGER NOT NULL,
	conversation_id INTEGER NOT NULL REFERENCES most_current_archive_conversation(id) ON DELETE CASCADE,
	native_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	sender_name TEXT NOT NULL,
	timestamp INTEGER NOT NULL,
	summary TEXT NOT NULL,
	outgoing INTEGER NOT NULL,
	retained INTEGER NOT NULL,
	relation_type TEXT NOT NULL,
	relates_to TEXT NOT NULL,
	attachment TEXT NOT NULL,
	attachment_unavailable INTEGER NOT NULL,
	UNIQUE (archive_id, source_id)
);
CREATE INDEX IF NOT EXISTS most_current_archive_item_conversation_idx
	ON most_current_archive_item(conversation_id, timestamp, id);
`

var ErrCurrentArchive = errors.New("invalid current-library archive import")
var ErrCurrentArchiveProfile = errors.New("The active profile changed. Review the archive again.")

// CurrentArchiveImport is read from a trusted, verified portable stage. Source IDs are
// local to that archive, and the same content ID may be applied in multiple selections.
type CurrentArchiveImport struct {
	ID                    string
	Transfer              bool
	Origin                string
	Carried               []CurrentArchiveImport
	ContactDecisions      iter.Seq2[ArchiveContactDecision, error]
	Accounts              iter.Seq2[CurrentArchiveAccount, error]
	ExpectedActiveProfile string
	Contacts              iter.Seq2[CurrentArchiveContact, error]
	Conversations         iter.Seq2[CurrentArchiveConversation, error]
	Items                 iter.Seq2[CurrentArchiveItem, error]
	Members               iter.Seq2[CurrentArchiveParticipant, error]
	Participants          iter.Seq2[CurrentArchiveParticipant, error]
	Graph                 iter.Seq2[CurrentArchiveGraphRecord, error]
	OpenBlob              func(hash string) (io.ReadCloser, error)
}

// CurrentArchiveGraphRecord preserves one allowlisted portable Graph row.
// Origin is the original archive when the enclosing export carried it forward.
type CurrentArchiveGraphRecord struct {
	Origin, Table, Key, Data string
}

type CurrentArchiveAccount struct {
	SourceID, Network, Kind, ProviderID, Label string
}

type CurrentArchiveContact struct {
	SourceID   int64
	Name       string
	Identities []CurrentArchiveIdentity
}

type CurrentArchiveIdentity struct {
	SourceID                int64
	Network, NativeID, Name string
	Fields                  []CurrentArchiveField
}

type CurrentArchiveField struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type CurrentArchiveConversation struct {
	SourceID                                              int64
	Network, AccountID, ProviderID, NativeID, Kind, Title string
}

type CurrentArchiveItem struct {
	SourceID, ConversationSourceID, Timestamp                                int64
	NativeID, Kind, SenderName, Summary, RelationType, RelatesTo, Attachment string
	Outgoing, Retained, AttachmentUnavailable                                bool
}

type CurrentArchiveReceipt struct {
	ArchiveID                string `json:"archive_id"`
	ProfileID                string `json:"profile_id"`
	AccountsAdded            int64  `json:"accounts_added"`
	ContactDecisionConflicts int64  `json:"contact_decision_conflicts"`
	ContactDecisionsAdded    int64  `json:"contact_decisions_added"`
	ContactsAdded            int64  `json:"contacts_added"`
	IdentitiesAdded          int64  `json:"identities_added"`
	ConversationsAdded       int64  `json:"conversations_added"`
	ItemsAdded               int64  `json:"items_added"`
	UnavailableAttachments   int64  `json:"unavailable_attachments"`
	MembersAdded             int64  `json:"members_added"`
	ParticipantsAdded        int64  `json:"participants_added"`
	GraphRowsAdded           int64  `json:"graph_rows_added"`
}

func ValidCurrentArchiveHash(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// ApplyCurrentArchive appends only archive-owned rows. It never writes connector,
// notification, send, or canonical contact state.
func (s *Store) ApplyCurrentArchive(ctx context.Context, profileID string, archive CurrentArchiveImport) (CurrentArchiveReceipt, error) {
	if !ValidCurrentArchiveHash(archive.ID) {
		return CurrentArchiveReceipt{}, ErrCurrentArchive
	}
	if profileID == "" {
		profileID = GlobalProfile
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CurrentArchiveReceipt{}, err
	}
	defer tx.Rollback()
	if archive.ExpectedActiveProfile != "" {
		var active string
		err = tx.QueryRowContext(ctx, `SELECT coalesce(nullif((SELECT value FROM most_pref
			WHERE scope='' AND key='profile.active'),''),?)`, GlobalProfile).Scan(&active)
		if err != nil {
			return CurrentArchiveReceipt{}, err
		}
		destination := active
		if destination == EverythingProfile {
			destination = GlobalProfile
		}
		if active != archive.ExpectedActiveProfile || destination != profileID {
			return CurrentArchiveReceipt{}, ErrCurrentArchiveProfile
		}
	}

	if profileID != GlobalProfile {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM most_profile WHERE id = ?)`, profileID).Scan(&exists); err != nil {
			return CurrentArchiveReceipt{}, err
		}
		if !exists {
			return CurrentArchiveReceipt{}, ErrCurrentArchive
		}
	}
	receipt := CurrentArchiveReceipt{ArchiveID: archive.ID, ProfileID: profileID}
	if err = applyCurrentArchiveScope(ctx, tx, archive, &receipt); err != nil {
		return CurrentArchiveReceipt{}, err
	}
	for _, carried := range archive.Carried {
		if err = applyCurrentArchiveScope(ctx, tx, carried, &receipt); err != nil {
			return CurrentArchiveReceipt{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return CurrentArchiveReceipt{}, err
	}
	return receipt, nil
}

func applyCurrentArchiveScope(ctx context.Context, tx *sql.Tx, archive CurrentArchiveImport, receipt *CurrentArchiveReceipt) error {
	if !ValidCurrentArchiveHash(archive.ID) {
		return ErrCurrentArchive
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO most_current_archive (id,profile_id,imported_ts) VALUES (?,?,?)
		ON CONFLICT (id) DO NOTHING`, archive.ID, receipt.ProfileID, now()); err != nil {
		return err
	}
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT profile_id FROM most_current_archive WHERE id = ?`, archive.ID).Scan(&owner); err != nil {
		return err
	}
	if owner != receipt.ProfileID {
		return ErrCurrentArchiveProfile
	}
	for _, apply := range []func(context.Context, *sql.Tx, CurrentArchiveImport, *CurrentArchiveReceipt) error{
		applyCurrentArchiveContacts, applyCurrentArchiveHistory, applyCurrentArchiveParticipants, applyCurrentArchiveGraph,
	} {
		if err := apply(ctx, tx, archive, receipt); err != nil {
			return err
		}
	}
	if archive.Transfer {
		if err := applyArchiveContactDecisions(ctx, tx, archive, receipt); err != nil {
			return err
		}
		if err := applyTransferProjection(ctx, tx, archive, receipt); err != nil {
			return err
		}
		return supersedeArchiveContactGroups(ctx, tx, archive)
	}
	return nil
}

func applyCurrentArchiveContacts(ctx context.Context, tx *sql.Tx, archive CurrentArchiveImport, receipt *CurrentArchiveReceipt) error {
	if archive.Contacts == nil {
		return nil
	}
	for contact, err := range archive.Contacts {
		if err != nil {
			return err
		}
		if contact.SourceID == 0 || len(contact.Name) > 4096 || len(contact.Identities) > 512 {
			return ErrCurrentArchive
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO most_current_archive_contact (archive_id, source_id, name)
			VALUES (?,?,?) ON CONFLICT (archive_id,source_id) DO NOTHING`, archive.ID, contact.SourceID, contact.Name)
		if err != nil {
			return err
		}
		added, err := res.RowsAffected()
		if err != nil {
			return err
		}
		receipt.ContactsAdded += added
		var contactID int64
		if err = tx.QueryRowContext(ctx, `SELECT id FROM most_current_archive_contact WHERE archive_id=? AND source_id=?`,
			archive.ID, contact.SourceID).Scan(&contactID); err != nil {
			return err
		}
		for _, identity := range contact.Identities {
			if identity.SourceID <= 0 || identity.Network == "" || len(identity.Network) > 64 ||
				identity.NativeID == "" || len(identity.NativeID) > 4096 || len(identity.Name) > 4096 {
				return ErrCurrentArchive
			}
			fields, err := json.Marshal(identity.Fields)
			if err != nil || len(fields) > 64_000 {
				return ErrCurrentArchive
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO most_current_archive_identity
				(archive_id,source_id,contact_id,network,native_id,name,fields)
				VALUES (?,?,?,?,?,?,?) ON CONFLICT (archive_id,source_id) DO NOTHING`,
				archive.ID, identity.SourceID, contactID, identity.Network, identity.NativeID, identity.Name, string(fields))
			if err != nil {
				return err
			}
			added, err := res.RowsAffected()
			if err != nil {
				return err
			}
			receipt.IdentitiesAdded += added
		}
	}
	return nil
}

func applyCurrentArchiveHistory(ctx context.Context, tx *sql.Tx, archive CurrentArchiveImport, receipt *CurrentArchiveReceipt) error {
	if archive.Conversations != nil {
		for conv, err := range archive.Conversations {
			if err != nil {
				return err
			}
			if conv.SourceID <= 0 || conv.NativeID == "" || len(conv.Network) > 64 || len(conv.Kind) > 64 ||
				len(conv.AccountID) > 4096 || len(conv.ProviderID) > 4096 || len(conv.NativeID) > 4096 || len(conv.Title) > 4096 {
				return ErrCurrentArchive
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO most_current_archive_conversation
				(archive_id,source_id,network,account_id,provider_id,native_id,kind,title)
				VALUES (?,?,?,?,?,?,?,?) ON CONFLICT (archive_id,source_id) DO NOTHING`,
				archive.ID, conv.SourceID, conv.Network, conv.AccountID, conv.ProviderID, conv.NativeID, conv.Kind, conv.Title)
			if err != nil {
				return err
			}
			added, err := res.RowsAffected()
			if err != nil {
				return err
			}
			receipt.ConversationsAdded += added
		}
	}
	if archive.Items == nil {
		return nil
	}
	for item, err := range archive.Items {
		if err != nil {
			return err
		}
		if item.SourceID <= 0 || item.ConversationSourceID <= 0 || (item.Kind != "message" && item.Kind != "email") ||
			item.NativeID == "" || len(item.NativeID) > 4096 || len(item.SenderName) > 4096 || len(item.Summary) > 1<<20 ||
			len(item.RelationType) > 64 || len(item.RelatesTo) > 4096 || (item.Attachment != "" && !ValidCurrentArchiveHash(item.Attachment)) {
			return ErrCurrentArchive
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO most_current_archive_item
			(archive_id,source_id,conversation_id,native_id,kind,sender_name,timestamp,summary,outgoing,retained,relation_type,relates_to,attachment,attachment_unavailable)
			VALUES (?, ?, (SELECT id FROM most_current_archive_conversation WHERE archive_id=? AND source_id=?), ?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT (archive_id,source_id) DO NOTHING`,
			archive.ID, item.SourceID, archive.ID, item.ConversationSourceID, item.NativeID, item.Kind, item.SenderName,
			item.Timestamp, item.Summary, item.Outgoing, item.Retained, item.RelationType, item.RelatesTo, item.Attachment, item.AttachmentUnavailable)
		if err != nil {
			return err
		}
		added, err := res.RowsAffected()
		if err != nil {
			return err
		}
		receipt.ItemsAdded += added
		if item.AttachmentUnavailable {
			receipt.UnavailableAttachments += added
		}
	}
	return nil
}
