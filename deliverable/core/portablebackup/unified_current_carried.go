package portablebackup

import (
	"context"
	"database/sql"
	"strings"

	"most/core/store"
)

func prependArchiveScope(prefix, statement string) string {
	if prefix == "" {
		return statement
	}
	if rest, ok := strings.CutPrefix(statement, "WITH "); ok {
		return prefix + ", " + rest
	}
	return prefix + " " + statement
}

func setArchiveHistory(ctx context.Context, db *sql.DB, prefix string, archive *store.CurrentArchiveImport) {
	archive.Conversations = archiveRows(ctx, db, prependArchiveScope(prefix, `SELECT id,network,account_id,provider_id,native_id,kind,title
		FROM conversations WHERE id>0 AND native_id<>'' ORDER BY id`), func(row *sql.Rows, value *store.CurrentArchiveConversation) error {
		return row.Scan(&value.SourceID, &value.Network, &value.AccountID, &value.ProviderID, &value.NativeID, &value.Kind, &value.Title)
	})
	archive.Items = archiveRows(ctx, db, prependArchiveScope(prefix, `SELECT m.id,m.conversation_id,m.timestamp,m.native_id,m.kind,coalesce(i.name,''),
		m.summary,m.relation_type,m.relates_to,m.attachment,m.outgoing,m.retained,m.attachment_unavailable`+currentArchiveMessagesFrom+
		` ORDER BY m.id`), func(row *sql.Rows, value *store.CurrentArchiveItem) error {
		return row.Scan(&value.SourceID, &value.ConversationSourceID, &value.Timestamp, &value.NativeID, &value.Kind,
			&value.SenderName, &value.Summary, &value.RelationType, &value.RelatesTo, &value.Attachment, &value.Outgoing,
			&value.Retained, &value.AttachmentUnavailable)
	})
	archive.Members = archiveRows(ctx, db, prependArchiveScope(prefix, "SELECT r.conversation_id,r.identity_id"+currentArchiveMembersFrom),
		func(row *sql.Rows, value *store.CurrentArchiveParticipant) error {
			return row.Scan(&value.ParentSourceID, &value.IdentitySourceID)
		})
	archive.Participants = archiveRows(ctx, db, prependArchiveScope(prefix, "SELECT r.message_id,r.identity_id,r.role"+currentArchiveParticipantsFrom),
		func(row *sql.Rows, value *store.CurrentArchiveParticipant) error {
			return row.Scan(&value.ParentSourceID, &value.IdentitySourceID, &value.Role)
		})
}

func currentCarriedArchives(ctx context.Context, db *sql.DB, outer store.CurrentArchiveImport, manifest UnifiedManifest,
	selection UnifiedSelection, preview *CurrentArchivePreview,
) ([]store.CurrentArchiveImport, error) {
	tables := []string{"accounts", "people", "identities", "identity_keys", "person_identities",
		"conversations", "messages", "conversation_members", "message_participants"}
	if manifest.Version >= 4 {
		tables = append(tables, "contact_details", "device_contact_details")
	}
	if manifest.Version >= 5 {
		tables = append(tables, "account_labels")
	}
	if manifest.Version >= 6 {
		tables = append(tables, "contact_decisions", "contact_superseded")
	}
	var unions []string
	for _, table := range []string{"accounts", "identities", "conversations", "messages"} {
		unions = append(unions, "SELECT archive_id FROM carried_"+table)
	}
	if manifest.Version >= 6 && includes(selection.Categories, "contacts") {
		unions = append(unions, "SELECT archive_id FROM carried_contact_decisions")
	}
	rows, err := db.QueryContext(ctx, strings.Join(unions, " UNION ")+" ORDER BY archive_id LIMIT 4097")
	if err != nil {
		return nil, err
	}
	var sources []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil || !isDigest(id) {
			rows.Close()
			return nil, errInvalid
		}
		sources = append(sources, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(sources) > 4096 {
		return nil, errInvalid
	}
	var archives []store.CurrentArchiveImport
	for _, id := range sources {
		if id == outer.ID {
			continue
		}
		ctes := make([]string, 0, len(tables))
		for _, table := range tables {
			// The source ID is validated lowercase hex and the table names are
			// fixed above. Resolve only references from this original archive.
			ctes = append(ctes, table+" AS (SELECT * FROM main.carried_"+table+" WHERE archive_id='"+id+"')")
		}
		prefix := "WITH " + strings.Join(ctes, ", ")
		archive := store.CurrentArchiveImport{ID: id, Transfer: true, OpenBlob: outer.OpenBlob}
		accountQuery := `SELECT network,account_id,kind,provider_id,'' FROM accounts WHERE network<>'muxai' ORDER BY account_id`
		if manifest.Version >= 5 {
			accountQuery = `SELECT a.network,a.account_id,a.kind,a.provider_id,coalesce(l.label,'')
				FROM accounts a LEFT JOIN account_labels l ON l.account_id=a.account_id AND l.network=a.network
				WHERE a.network<>'muxai' ORDER BY a.account_id`
		}
		var accounts int64
		if err := db.QueryRowContext(ctx, prependArchiveScope(prefix, `SELECT count(*) FROM accounts WHERE network<>'muxai'`)).Scan(&accounts); err != nil {
			return nil, err
		}
		preview.Accounts += accounts
		preview.Unsupported["carried_contacts"] -= accounts
		if manifest.Version >= 5 && accounts > 0 {
			var labels int64
			const query = `SELECT count(*) FROM account_labels l JOIN accounts a
				ON a.account_id=l.account_id AND a.network=l.network WHERE a.network<>'muxai'`
			if err := db.QueryRowContext(ctx, prependArchiveScope(prefix, query)).Scan(&labels); err != nil {
				return nil, err
			}
			preview.Unsupported["carried_contacts"] -= labels
		}
		if accounts > 0 {
			archive.Accounts = archiveRows(ctx, db, prependArchiveScope(prefix, accountQuery),
				func(row *sql.Rows, value *store.CurrentArchiveAccount) error {
					return row.Scan(&value.Network, &value.SourceID, &value.Kind, &value.ProviderID, &value.Label)
				})
		}
		if includes(selection.Categories, "contacts") {
			if manifest.Version >= 6 {
				before := preview.ContactDecisions
				if err := setArchiveContactDecisions(ctx, db, prefix, preview, &archive); err != nil {
					return nil, err
				}
				preview.Unsupported["carried_contacts"] -= preview.ContactDecisions - before
			}
			var contacts, withoutIdentity int64
			seats := archiveContactSeats(manifest.Version)
			countQuery := currentArchiveContactCounts
			if manifest.Version >= 6 {
				countQuery = seats + ` SELECT (SELECT count(DISTINCT contact_id) FROM eligible_seats),
					(SELECT count(*) FROM people WHERE id NOT IN (SELECT contact_id FROM eligible_seats))`
			}
			query := prependArchiveScope(prefix, countQuery)
			if err := db.QueryRowContext(ctx, query).Scan(&contacts, &withoutIdentity); err != nil {
				return nil, err
			}
			if contacts > 0 {
				preview.Contacts += contacts
				archive.Contacts = scopedArchiveContacts(ctx, db, manifest.Version, prefix, seats)
			}
			// Categories count primary contacts. Other successfully used records are
			// counted separately from genuinely orphaned retained source rows.
			var identityRows, personRows, links, keys int64
			query = prefix + ` SELECT (SELECT count(*) FROM identities WHERE id>0 AND native_id<>''),
				(SELECT count(*) FROM people),
				(SELECT count(*) FROM person_identities p JOIN people g ON p.person_id=g.id
					JOIN identities i ON i.id=p.identity_id WHERE g.id>0 AND i.id>0 AND i.native_id<>''),
				(SELECT count(*) FROM identity_keys k JOIN identities i ON i.id=k.identity_id
					WHERE i.id>0 AND i.native_id<>'' AND k.kind IN ('email','phone','username')
					AND length(k.value) BETWEEN 1 AND 4096)`
			if err := db.QueryRowContext(ctx, query).Scan(&identityRows, &personRows, &links, &keys); err != nil {
				return nil, err
			}
			preview.Unsupported["carried_contacts"] -= identityRows + personRows - withoutIdentity + links + keys
			if manifest.Version >= 4 {
				var detailRows int64
				const query = `SELECT
					(SELECT count(*) FROM contact_details d WHERE json_valid(d.value)
						AND EXISTS(SELECT 1 FROM identities i WHERE i.id>0 AND i.native_id<>''
							AND d.scope='person:'||i.network||'/'||i.native_id)
						AND length(d.value->>'$.kind') BETWEEN 1 AND 64
						AND length(d.value->>'$.value') BETWEEN 1 AND 4096)
					+(SELECT count(*) FROM device_contact_details d JOIN identities i ON i.id=d.identity_id
						WHERE i.id>0 AND i.native_id<>'' AND EXISTS(
							SELECT 1 FROM json_each(CASE WHEN json_valid(d.details) THEN d.details ELSE '[]' END) j
							WHERE j.type='object' AND length(j.value->>'$.kind') BETWEEN 1 AND 64
								AND length(j.value->>'$.value') BETWEEN 1 AND 4096))`
				if err := db.QueryRowContext(ctx, prependArchiveScope(prefix, query)).Scan(&detailRows); err != nil {
					return nil, err
				}
				preview.Unsupported["carried_contacts"] -= detailRows
			}
		}
		if includes(selection.Categories, "history") {
			var conversations, items, attachments, unavailable, members, participants int64
			query := prefix + ` SELECT
				(SELECT count(*) FROM conversations WHERE id>0 AND native_id<>''),
				(SELECT count(*)` + currentArchiveMessagesFrom + `),
				(SELECT coalesce(sum(m.attachment<>''),0)` + currentArchiveMessagesFrom + `),
				(SELECT coalesce(sum(m.attachment_unavailable),0)` + currentArchiveMessagesFrom + `),
				(SELECT count(*)` + currentArchiveMembersFrom + `),
				(SELECT count(*)` + currentArchiveParticipantsFrom + `)`
			if err := db.QueryRowContext(ctx, query).Scan(&conversations, &items, &attachments, &unavailable, &members, &participants); err != nil {
				return nil, err
			}
			preview.Conversations += conversations
			preview.Items += items
			preview.Attachments += attachments
			preview.Unavailable += unavailable
			preview.Members += members
			preview.Participants += participants
			preview.Unsupported["carried_history"] -= conversations + items + members + participants
			if conversations > 0 {
				setArchiveHistory(ctx, db, prefix, &archive)
			}
		}
		if archive.Accounts != nil || archive.Contacts != nil || archive.Conversations != nil || archive.ContactDecisions != nil {
			archives = append(archives, archive)
		}
	}
	for _, category := range []string{"carried_contacts", "carried_history"} {
		if preview.Unsupported[category] <= 0 {
			delete(preview.Unsupported, category)
		}
	}
	return archives, nil
}
