package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
)

const archiveTransferSchema = `
CREATE TABLE IF NOT EXISTS most_archive_account (
	id TEXT PRIMARY KEY,
	profile_id TEXT NOT NULL,
	archive_id TEXT NOT NULL REFERENCES most_current_archive(id) ON DELETE CASCADE,
	network TEXT NOT NULL,
	kind TEXT NOT NULL,
	source_account TEXT NOT NULL,
	provider_id TEXT NOT NULL,
	label TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS most_archive_account_profile_idx ON most_archive_account(profile_id, id);
CREATE TABLE IF NOT EXISTS most_archive_person (
	archive_contact_id INTEGER PRIMARY KEY REFERENCES most_current_archive_contact(id) ON DELETE CASCADE,
	person_id INTEGER NOT NULL,
	profile_id TEXT NOT NULL,
	synthetic INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS most_archive_person_local_idx ON most_archive_person(person_id, profile_id);
CREATE TABLE IF NOT EXISTS most_archive_chat (
	archive_chat_id INTEGER PRIMARY KEY REFERENCES most_current_archive_conversation(id) ON DELETE CASCADE,
	conversation_id INTEGER NOT NULL REFERENCES most_conversation(id) ON DELETE CASCADE,
	profile_id TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS most_archive_chat_local_idx ON most_archive_chat(conversation_id);
CREATE TABLE IF NOT EXISTS most_archive_message (
	archive_item_id INTEGER PRIMARY KEY REFERENCES most_current_archive_item(id) ON DELETE CASCADE,
	item_id INTEGER NOT NULL REFERENCES most_item(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS most_archive_message_local_idx ON most_archive_message(item_id);
CREATE TABLE IF NOT EXISTS most_archive_origin (
	archive_id TEXT PRIMARY KEY REFERENCES most_current_archive(id) ON DELETE CASCADE,
	origin TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS most_archive_origin_source_idx ON most_archive_origin(origin, archive_id);
`

type ArchiveAccount struct {
	Account
	ProfileID string
}

func archiveSourceKey(parts ...string) string {
	encoded, _ := json.Marshal(parts)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func applyTransferProjection(ctx context.Context, tx *sql.Tx, archive CurrentArchiveImport, receipt *CurrentArchiveReceipt) error {
	if archive.Origin != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO most_archive_origin VALUES(?,?) ON CONFLICT DO NOTHING`, archive.ID, archive.Origin); err != nil {
			return err
		}
	}
	if err := projectArchiveLibrary(ctx, tx, archive.ID); err != nil {
		return err
	}
	if archive.Accounts == nil {
		return nil
	}
	for account, err := range archive.Accounts {
		if err != nil {
			return err
		}
		if account.SourceID == "" || account.Network == "" || len(account.SourceID) > 4096 ||
			len(account.Network) > 64 || len(account.Kind) > 64 || len(account.ProviderID) > 4096 || len(account.Label) > 4096 {
			return ErrCurrentArchive
		}
		source := archive.Origin
		if source == "" {
			source = archive.ID
		}
		id := "archive:" + archiveSourceKey(receipt.ProfileID, source, account.Network, account.SourceID, account.ProviderID)
		result, err := tx.ExecContext(ctx, `INSERT INTO most_archive_account(id,profile_id,archive_id,network,kind,source_account,provider_id,label)
			VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, id, receipt.ProfileID, archive.ID,
			account.Network, account.Kind, account.SourceID, account.ProviderID, account.Label)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		receipt.AccountsAdded += n
	}
	return nil
}

func (s *Store) ListArchiveAccounts(ctx context.Context, profileID string) ([]ArchiveAccount, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT a.id,a.profile_id,a.network,a.kind,r.imported_ts,a.label
		FROM most_archive_account a JOIN most_current_archive r ON r.id=a.archive_id
		WHERE (? OR a.profile_id=?) AND NOT EXISTS (SELECT 1 FROM most_account live
			WHERE live.id=a.source_account AND live.network=a.network AND coalesce(live.login_id,'')=a.provider_id)
		ORDER BY a.network,a.id`, profileID == EverythingProfile, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArchiveAccount
	for rows.Next() {
		var a ArchiveAccount
		if err = rows.Scan(&a.ID, &a.ProfileID, &a.Network, &a.Kind, &a.CreatedTS, &a.RemoteName); err != nil {
			return nil, err
		}
		a.State = "needs_sign_in"
		a.UpdatedTS = a.CreatedTS
		out = append(out, a)
	}
	return out, rows.Err()
}

const archiveTransferVersion = 60

func projectArchiveLibrary(ctx context.Context, tx *sql.Tx, archiveID string) error {
	// Existing archive scopes and projections already encode which categories were selected.
	// Every statement is safe to rerun and appends only archive-owned rows.
	decisionMatch := ""
	if archiveID != "" {
		decisionMatch = `AND (NOT EXISTS (SELECT 1 FROM most_archive_contact_decision d WHERE d.archive_id=c.archive_id)
			OR count(DISTINCT ai.source_id)=(SELECT count(*) FROM most_current_archive_identity i WHERE i.contact_id=c.id))`
	}
	for _, query := range archiveProjectionSQL {
		query = strings.ReplaceAll(query, "{{contact_decisions}}", decisionMatch)
		if _, err := tx.ExecContext(ctx, query, sql.Named("archive", archiveID)); err != nil {
			return err
		}
	}
	return nil
}

var archiveProjectionSQL = []string{
	// A uniquely matched canonical person takes precedence. The distinct identity source
	// keys are stronger evidence than names, phone numbers or display labels.
	`INSERT INTO most_archive_person(archive_contact_id,person_id,profile_id)
	SELECT c.id,min(link.person_id),a.profile_id
	FROM most_current_archive_contact c JOIN most_current_archive a ON a.id=c.archive_id
	JOIN most_current_archive_identity ai ON ai.contact_id=c.id
	JOIN most_identity i ON i.network=ai.network AND i.native_id=ai.native_id
	JOIN most_person_identity link ON link.identity_id=i.id
	WHERE (@archive='' OR a.id=@archive)
	GROUP BY c.id HAVING count(DISTINCT link.person_id)=1 {{contact_decisions}}
	ON CONFLICT DO NOTHING`,
	// Consecutive signed snapshots of the same installation can contain the same person.
	// Match a unique prior person using the complete nonempty exact identity set.
	`INSERT INTO most_archive_person(archive_contact_id,person_id,profile_id,synthetic)
	SELECT c.id,min(mapped.person_id),owner.profile_id,min(mapped.synthetic)
	FROM most_current_archive_contact c JOIN most_current_archive owner ON owner.id=c.archive_id
	JOIN most_archive_origin origin ON origin.archive_id=c.archive_id
	JOIN most_archive_origin predecessor ON predecessor.origin=origin.origin AND predecessor.archive_id<>c.archive_id
	JOIN most_current_archive_contact old ON old.archive_id=predecessor.archive_id
	JOIN most_archive_person mapped ON mapped.archive_contact_id=old.id AND mapped.profile_id=owner.profile_id
	JOIN most_person local ON local.id=mapped.person_id
	WHERE (@archive='' OR c.archive_id=@archive)
	AND EXISTS (SELECT 1 FROM most_current_archive_identity fresh WHERE fresh.contact_id=c.id)
	AND NOT EXISTS (SELECT network,native_id FROM most_current_archive_identity WHERE contact_id=c.id
		EXCEPT SELECT network,native_id FROM most_current_archive_identity WHERE contact_id=old.id)
	AND NOT EXISTS (SELECT network,native_id FROM most_current_archive_identity WHERE contact_id=old.id
		EXCEPT SELECT network,native_id FROM most_current_archive_identity WHERE contact_id=c.id)
	GROUP BY c.id HAVING count(DISTINCT mapped.person_id)=1 ON CONFLICT DO NOTHING`,

	// The projection identity neither matches provider IDs nor creates address keys for
	// routing. Its display fields remain associated with the archived source separately.
	`INSERT INTO most_identity(network,native_id,display_name)
	SELECT 'mux_archive','archive-contact/'||c.id,c.name FROM most_current_archive_contact c
	WHERE (@archive='' OR c.archive_id=@archive)
	AND NOT EXISTS (SELECT 1 FROM most_archive_person p WHERE p.archive_contact_id=c.id)
	ON CONFLICT(network,native_id) DO NOTHING`,
	`INSERT INTO most_archive_person(archive_contact_id,person_id,profile_id,synthetic)
	SELECT c.id, max((SELECT coalesce(max(id),0) FROM most_person),(SELECT coalesce(max(person_id),0) FROM most_archive_person)) + row_number() OVER (ORDER BY c.id),
		a.profile_id,1
	FROM most_current_archive_contact c JOIN most_current_archive a ON a.id=c.archive_id
	WHERE (@archive='' OR a.id=@archive)
	AND NOT EXISTS (SELECT 1 FROM most_archive_person p WHERE p.archive_contact_id=c.id)
	ON CONFLICT DO NOTHING`,
	`INSERT INTO most_person(id,display_name,tier)
	SELECT p.person_id,c.name,'card' FROM most_current_archive_contact c
	JOIN most_archive_person p ON p.archive_contact_id=c.id AND p.synthetic=1
	WHERE (@archive='' OR c.archive_id=@archive)
	ON CONFLICT(id) DO NOTHING`,
	`INSERT INTO most_person_identity(person_id,identity_id,source,confidence)
	SELECT p.person_id,i.id,'mux_archive',1 FROM most_current_archive_contact c
	JOIN most_archive_person p ON p.archive_contact_id=c.id AND p.synthetic=1
	JOIN most_identity i ON i.network='mux_archive' AND i.native_id='archive-contact/'||c.id
	WHERE (@archive='' OR c.archive_id=@archive)
	AND p.person_id IN (SELECT id FROM most_person)
	ON CONFLICT DO NOTHING`,

	// An authenticated source installation can publish a later snapshot of a chat.
	// Reuse the same local conversation only when the complete provider tuple matches.
	`INSERT INTO most_archive_chat(archive_chat_id,conversation_id,profile_id)
	SELECT c.id,min(old.conversation_id),a.profile_id
	FROM most_current_archive_conversation c JOIN most_current_archive a ON a.id=c.archive_id
	JOIN most_archive_origin origin ON origin.archive_id=a.id
	JOIN most_archive_origin previous ON previous.origin=origin.origin AND previous.archive_id<>a.id
	JOIN most_current_archive_conversation p ON p.archive_id=previous.archive_id AND p.network=c.network
		AND p.account_id=c.account_id AND p.provider_id=c.provider_id AND p.native_id=c.native_id AND p.kind=c.kind
	JOIN most_archive_chat old ON old.archive_chat_id=p.id AND old.profile_id=a.profile_id
	WHERE (@archive='' OR a.id=@archive)
	GROUP BY c.id ON CONFLICT DO NOTHING`,
	`INSERT INTO most_conversation(account_id,native_id,kind,title,thread_kind)
	SELECT 'archive-chat:'||c.id,'archive-chat/'||c.id,
		CASE WHEN c.kind='email_thread' THEN 'email_thread' WHEN c.kind='dm' THEN 'dm' ELSE 'group' END,
		c.title,'group'
	FROM most_current_archive_conversation c
	WHERE (@archive='' OR c.archive_id=@archive)
	AND NOT EXISTS (SELECT 1 FROM most_archive_chat m WHERE m.archive_chat_id=c.id)
	ON CONFLICT(native_id) DO NOTHING`,
	`INSERT INTO most_archive_chat(archive_chat_id,conversation_id,profile_id)
	SELECT c.id,live.id,a.profile_id FROM most_current_archive_conversation c
	JOIN most_current_archive a ON a.id=c.archive_id
	JOIN most_conversation live ON live.native_id='archive-chat/'||c.id AND live.account_id='archive-chat:'||c.id
	WHERE (@archive='' OR a.id=@archive)
	ON CONFLICT DO NOTHING`,
	// Native message IDs are exact only inside the matched source conversation.
	`INSERT INTO most_archive_message(archive_item_id,item_id)
	SELECT i.id,min(old.item_id) FROM most_current_archive_item i
	JOIN most_archive_chat c ON c.archive_chat_id=i.conversation_id
	JOIN most_archive_chat p ON p.conversation_id=c.conversation_id AND p.archive_chat_id<>c.archive_chat_id
	JOIN most_current_archive_item prior ON prior.conversation_id=p.archive_chat_id AND prior.native_id=i.native_id
	JOIN most_archive_message old ON old.archive_item_id=prior.id
	WHERE (@archive='' OR i.archive_id=@archive)
	GROUP BY i.id ON CONFLICT DO NOTHING`,
	`INSERT INTO most_item(account_id,conversation_id,kind,native_id,event_type,from_me,ts,summary,payload,blob_ref,relation_type,relates_to)
	SELECT live.account_id,live.id,i.kind,'archive-message/'||i.id,
		CASE WHEN i.kind='email' THEN '' ELSE 'm.room.message' END,
		i.outgoing,i.timestamp,i.summary,json_object('archive_sender',i.sender_name,'archive_retained',i.retained,
			'archive_attachment_unavailable',i.attachment_unavailable,'body',i.summary,'msgtype','m.text'),
		CASE WHEN i.attachment<>'' THEN 'mxc://most.local/'||i.attachment ELSE '' END,i.relation_type,
		coalesce((SELECT 'archive-message/'||target.id FROM most_current_archive_item target
			WHERE target.conversation_id=i.conversation_id AND target.native_id=i.relates_to ORDER BY target.id LIMIT 1),'')
	FROM most_current_archive_item i JOIN most_archive_chat c ON c.archive_chat_id=i.conversation_id
	JOIN most_conversation live ON live.id=c.conversation_id
	WHERE (@archive='' OR i.archive_id=@archive)
	AND NOT EXISTS (SELECT 1 FROM most_archive_message m WHERE m.archive_item_id=i.id)
	ON CONFLICT(native_id) DO NOTHING`,
	`INSERT INTO most_archive_message(archive_item_id,item_id)
	SELECT i.id,live.id FROM most_current_archive_item i JOIN most_item live ON live.native_id='archive-message/'||i.id
	WHERE (@archive='' OR i.archive_id=@archive)
	ON CONFLICT DO NOTHING`,
	// A later Contacts selection fills the supported roster and recipient references.
	`INSERT INTO most_conversation_identity(conversation_id,identity_id)
	SELECT chat.conversation_id,local.id FROM most_current_archive_member member
	JOIN most_current_archive_conversation c ON c.archive_id=member.archive_id AND c.source_id=member.conversation_source_id
	JOIN most_archive_chat chat ON chat.archive_chat_id=c.id
	JOIN most_current_archive_identity identity ON identity.archive_id=member.archive_id AND identity.source_id=member.identity_source_id
	JOIN most_archive_person mapped ON mapped.archive_contact_id=identity.contact_id
	JOIN most_person_identity member_identity ON member_identity.person_id=mapped.person_id
	JOIN most_identity local ON local.id=member_identity.identity_id AND (local.network='mux_archive' OR
		(local.network=identity.network AND local.native_id=identity.native_id))
	WHERE (@archive='' OR member.archive_id=@archive)
	ON CONFLICT DO NOTHING`,
	`INSERT INTO most_item_identity(item_id,identity_id,role)
	SELECT message.item_id,local.id,part.role FROM most_current_archive_participant part
	JOIN most_current_archive_item i ON i.archive_id=part.archive_id AND i.source_id=part.item_source_id
	JOIN most_archive_message message ON message.archive_item_id=i.id
	JOIN most_current_archive_identity identity ON identity.archive_id=part.archive_id AND identity.source_id=part.identity_source_id
	JOIN most_archive_person mapped ON mapped.archive_contact_id=identity.contact_id
	JOIN most_person_identity member_identity ON member_identity.person_id=mapped.person_id
	JOIN most_identity local ON local.id=member_identity.identity_id AND (local.network='mux_archive' OR
		(local.network=identity.network AND local.native_id=identity.native_id))
	WHERE (@archive='' OR part.archive_id=@archive) AND (part.role<>'bcc' OR i.outgoing=1)
	ON CONFLICT DO NOTHING`,
	`UPDATE most_item AS live SET payload=json_set(payload,'$.archive_participants',json(coalesce((
		SELECT json_group_array(json(fields) ORDER BY role,source_id) FROM (
			SELECT DISTINCT part.role,part.identity_source_id AS source_id,
				CASE WHEN resolved.person_id IS NULL THEN json_object('role',part.role,'label',
					coalesce(nullif(identity.name,''),'Unknown contact'))
				ELSE json_object('role',part.role,'label',coalesce(nullif(identity.name,''),'Unknown contact'),
					'person_id',resolved.person_id) END AS fields
			FROM most_archive_message m JOIN most_current_archive_item original ON original.id=m.archive_item_id
			JOIN most_current_archive_participant part ON part.archive_id=original.archive_id AND part.item_source_id=original.source_id
			LEFT JOIN most_current_archive_identity identity ON identity.archive_id=part.archive_id AND identity.source_id=part.identity_source_id
			LEFT JOIN most_archive_person resolved ON resolved.archive_contact_id=identity.contact_id
			WHERE m.item_id=live.id AND (part.role<>'bcc' OR original.outgoing=1)
		)),'[]')))
	WHERE live.id IN (SELECT m.item_id FROM most_archive_message m JOIN most_current_archive_item i ON i.id=m.archive_item_id
		WHERE @archive='' OR i.archive_id=@archive)`,

	`UPDATE most_conversation AS live SET last_activity_ts=coalesce(
		(SELECT max(ts) FROM most_item WHERE conversation_id=live.id AND relation_type=''),0)
	WHERE live.id IN (SELECT p.conversation_id FROM most_archive_chat p
		JOIN most_current_archive_conversation c ON c.id=p.archive_chat_id WHERE @archive='' OR c.archive_id=@archive)`,
}

// archiveTimeline selects historical items whose exact source matches a live conversation
// already admitted to this page. Existing native item IDs take precedence.
func archiveTimeline(conversations string, args []any, profile string) (string, []any) {
	if profile == "" {
		profile = GlobalProfile
	}
	where := `it.conversation_id IN (` + conversations + `) OR EXISTS (
		SELECT 1 FROM most_archive_message materialized
		JOIN most_current_archive_item original ON original.id=materialized.archive_item_id
		JOIN most_current_archive_conversation source ON source.id=original.conversation_id
		JOIN most_current_archive receipt ON receipt.id=source.archive_id
		JOIN most_account a ON a.id=source.account_id AND a.network=source.network AND a.login_id=source.provider_id
		JOIN most_conversation target ON target.account_id=a.id AND target.native_id=source.native_id AND target.kind=source.kind
		WHERE materialized.item_id=it.id AND source.provider_id<>''
			AND (receipt.profile_id=? OR ?)
			AND target.id IN (` + conversations + `)
			AND NOT EXISTS (SELECT 1 FROM most_item existing WHERE existing.conversation_id=target.id
				AND existing.native_id=original.native_id))`
	all := append([]any{}, args...)
	all = append(all, profile, profile == EverythingProfile)
	return where, append(all, args...)
}

// preferLiveArchiveChats suppresses a read-only Inbox duplicate when the exact live
// conversation is already present in that same filtered list.
func (s *Store) preferLiveArchiveChats(ctx context.Context, conversations []*Conversation) ([]*Conversation, error) {
	live := make(map[int64]bool)
	archived := false
	for _, conversation := range conversations {
		if conversation.ArchiveReadOnly {
			archived = true
		} else {
			live[conversation.ID] = true
		}
	}
	if !archived || len(live) == 0 {
		return conversations, nil
	}
	rows, err := s.queryer().QueryContext(ctx, `SELECT DISTINCT p.conversation_id,target.id
		FROM most_archive_chat p
		JOIN most_current_archive_conversation source ON source.id=p.archive_chat_id
		JOIN most_account account ON account.id=source.account_id AND account.network=source.network
			AND account.login_id=source.provider_id
		JOIN most_conversation target ON target.account_id=account.id AND target.native_id=source.native_id
			AND target.kind=source.kind
		WHERE source.provider_id<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	shadowed := make(map[int64]bool)
	for rows.Next() {
		var local, target int64
		if err := rows.Scan(&local, &target); err != nil {
			return nil, err
		}
		if live[target] {
			shadowed[local] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := conversations[:0]
	for _, conversation := range conversations {
		if !shadowed[conversation.ID] {
			out = append(out, conversation)
		}
	}
	return out, nil
}

// ArchivePersonScope returns the original owner of an archive-only contact.
func (s *Store) ArchivePersonScope(ctx context.Context, personID int64) (string, error) {
	var owner string
	err := s.queryer().QueryRowContext(ctx, `SELECT profile_id FROM most_archive_person
		WHERE person_id=? AND synthetic=1 ORDER BY archive_contact_id LIMIT 1`, personID).Scan(&owner)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return owner, err
}

type ArchivePersonField struct {
	CurrentArchiveField
	Network string
}

func (s *Store) ArchivePersonDetails(ctx context.Context, personID int64, profileID string) ([]ArchivePersonField, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT DISTINCT json_extract(field.value,'$.kind'),
		json_extract(field.value,'$.value'), source.network FROM most_archive_person p
		JOIN most_current_archive_identity source ON source.contact_id=p.archive_contact_id,
		json_each(source.fields) field
		WHERE p.person_id=? AND (p.profile_id=? OR ?) AND json_type(field.value,'$.kind')='text'
		AND json_type(field.value,'$.value')='text' ORDER BY 1,2,3`,
		personID, profileID, profileID == EverythingProfile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArchivePersonField
	for rows.Next() {
		var field ArchivePersonField
		if err := rows.Scan(&field.Kind, &field.Value, &field.Network); err != nil {
			return nil, err
		}
		out = append(out, field)
	}
	return out, rows.Err()
}
