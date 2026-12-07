package portablebackup

import (
	"context"
	"database/sql"
	"strings"
)

// Carry retained imports under the archive they came from. The view-only local
// IDs are never presented to another device as fresh provider source IDs.
func carryRunningLibrary(ctx context.Context, tx *sql.Tx) error {
	for _, query := range runningLibraryCarry {
		if _, err := tx.ExecContext(ctx, query); err != nil {
			return err
		}
	}
	for _, table := range unifiedTables {
		if table.category != "graph" {
			continue
		}
		var values []string
		for _, column := range strings.Split(table.columnNames(), ", ") {
			values = append(values, "json_extract(r.data,'$."+column+"')")
		}
		query := "INSERT OR IGNORE INTO carried_" + table.name + " (" + table.carried().columnNames() +
			") SELECT " + values[0] + ",coalesce(nullif(r.origin,''),r.archive_id)," +
			strings.Join(values[1:], ",") + " FROM live.most_current_archive_graph r WHERE r.record_type=? ORDER BY r.id"
		if _, err := tx.ExecContext(ctx, query, table.name); err != nil {
			return err
		}
	}
	return nil
}

var runningLibraryCarry = []string{
	`INSERT OR IGNORE INTO carried_contact_superseded
		SELECT 'local',c.archive_id,c.source_id FROM live.most_archive_contact_superseded s
		JOIN live.most_current_archive_contact c ON c.id=s.archive_contact_id
		UNION ALL
		SELECT 'local',c.archive_id,c.source_id FROM live.most_current_archive_contact c
		JOIN live.most_archive_person current ON current.archive_contact_id=c.id
		WHERE EXISTS (
			SELECT 1 FROM live.most_archive_person prior
			WHERE prior.person_id=current.person_id AND prior.profile_id=current.profile_id
				AND prior.archive_contact_id<c.id
				AND NOT EXISTS (SELECT 1 FROM live.most_archive_contact_superseded s WHERE s.archive_contact_id=prior.archive_contact_id)
				AND NOT EXISTS (SELECT network,native_id FROM live.most_current_archive_identity WHERE contact_id=c.id
					EXCEPT SELECT network,native_id FROM live.most_current_archive_identity WHERE contact_id=prior.archive_contact_id)
				AND NOT EXISTS (SELECT network,native_id FROM live.most_current_archive_identity WHERE contact_id=prior.archive_contact_id
					EXCEPT SELECT network,native_id FROM live.most_current_archive_identity WHERE contact_id=c.id)
		)`,
	`INSERT OR IGNORE INTO carried_contact_decisions
		SELECT 'local',archive_id,op_id,ts,kind,args FROM live.most_archive_contact_decision`,
	`INSERT OR IGNORE INTO carried_accounts
		SELECT network,archive_id,source_account,kind,provider_id FROM live.most_archive_account`,
	`INSERT OR IGNORE INTO carried_account_labels
		SELECT network,archive_id,source_account,label FROM live.most_archive_account WHERE label<>''`,
	`INSERT OR IGNORE INTO carried_people
		SELECT 'local',archive_id,source_id,name,'',0,0,'card' FROM live.most_current_archive_contact`,
	`INSERT OR IGNORE INTO carried_identities
		SELECT network,archive_id,source_id,native_id,name,'',NULL FROM live.most_current_archive_identity`,
	`INSERT OR IGNORE INTO carried_person_identities
		SELECT i.network,i.archive_id,c.source_id,i.source_id,'archive',1 FROM live.most_current_archive_identity i
		JOIN live.most_current_archive_contact c ON c.id=i.contact_id`,
	`INSERT OR IGNORE INTO carried_identity_keys
		SELECT i.network,i.archive_id,i.source_id,field.value->>'$.kind',field.value->>'$.value'
		FROM live.most_current_archive_identity i,json_each(i.fields) field
		WHERE field.value->>'$.kind' IS NOT NULL AND field.value->>'$.value' IS NOT NULL`,
	`INSERT OR IGNORE INTO carried_conversations
		SELECT network,archive_id,source_id,account_id,provider_id,native_id,kind,title,'group',NULL
		FROM live.most_current_archive_conversation`,
	`INSERT OR IGNORE INTO carried_messages
		SELECT c.network,i.archive_id,i.source_id,c.source_id,i.native_id,i.kind,NULL,i.outgoing,
			i.timestamp,i.summary,i.retained,i.relates_to,i.relation_type,i.attachment,i.attachment_unavailable
		FROM live.most_current_archive_item i JOIN live.most_current_archive_conversation c ON c.id=i.conversation_id`,
	`INSERT OR IGNORE INTO carried_conversation_members
		SELECT c.network,m.archive_id,m.conversation_source_id,m.identity_source_id
		FROM live.most_current_archive_member m JOIN live.most_current_archive_conversation c
			ON c.archive_id=m.archive_id AND c.source_id=m.conversation_source_id`,
	`INSERT OR IGNORE INTO carried_message_participants
		SELECT c.network,p.archive_id,p.item_source_id,p.identity_source_id,p.role
		FROM live.most_current_archive_participant p JOIN live.most_current_archive_item i
			ON i.archive_id=p.archive_id AND i.source_id=p.item_source_id
		JOIN live.most_current_archive_conversation c ON c.id=i.conversation_id
		WHERE p.role<>'bcc' OR i.outgoing=1`,
	`DELETE FROM conversation_members WHERE conversation_id IN (SELECT conversation_id FROM live.most_archive_chat)`,
	`DELETE FROM message_participants WHERE message_id IN (SELECT item_id FROM live.most_archive_message)`,
	`DELETE FROM messages WHERE id IN (SELECT item_id FROM live.most_archive_message)`,
	`DELETE FROM conversations WHERE id IN (SELECT conversation_id FROM live.most_archive_chat)`,
	`DELETE FROM people WHERE id IN (SELECT person_id FROM live.most_archive_person WHERE synthetic=1)`,
	`DELETE FROM person_identities WHERE identity_id IN (SELECT id FROM identities WHERE network='mux_archive')`,
	`DELETE FROM identity_keys WHERE identity_id IN (SELECT id FROM identities WHERE network='mux_archive')`,
	`DELETE FROM identities WHERE network='mux_archive'`,
}
