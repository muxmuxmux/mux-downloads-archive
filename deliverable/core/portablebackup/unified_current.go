package portablebackup

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"iter"
	"os"
	"path/filepath"
	"strings"

	"most/core/store"
)

// CurrentArchivePreview counts the exact projection that can enter a running library.
type CurrentArchivePreview struct {
	ProfileID        string           `json:"profile_id,omitempty"`
	ProfileName      string           `json:"profile_name,omitempty"`
	Accounts         int64            `json:"accounts"`
	MapRows          int64            `json:"map_rows"`
	ContactDecisions int64            `json:"contact_decisions"`
	Contacts         int64            `json:"contacts"`
	Conversations    int64            `json:"conversations"`
	Items            int64            `json:"items"`
	Attachments      int64            `json:"attachments"`
	Unavailable      int64            `json:"unavailable_attachments"`
	Members          int64            `json:"conversation_memberships"`
	Participants     int64            `json:"message_participants"`
	GraphRows        int64            `json:"graph_rows"`
	Unsupported      map[string]int64 `json:"unsupported"`
}

// WithCurrentArchive reads a retained review and binds all iterators to its checked database.
// Neither preview nor apply opens the original archive or writes a second database.
func WithCurrentArchive(ctx context.Context, parent, token string, expected UnifiedInputReceipt,
	selection UnifiedSelection, use func(CurrentArchivePreview, store.CurrentArchiveImport) error,
) error {
	return withCurrentArchive(ctx, parent, token, expected, selection, false, use)
}

func WithTransferArchive(ctx context.Context, parent, token string, expected UnifiedInputReceipt,
	selection UnifiedSelection, use func(CurrentArchivePreview, store.CurrentArchiveImport) error,
) error {
	return withCurrentArchive(ctx, parent, token, expected, selection, true, use)
}

func withCurrentArchive(ctx context.Context, parent, token string, expected UnifiedInputReceipt,
	selection UnifiedSelection, transfer bool, use func(CurrentArchivePreview, store.CurrentArchiveImport) error,
) error {
	stage, original, err := openUnifiedReview(ctx, parent, token, expected)
	if err != nil {
		return err
	}
	if validateSelection(*original.Unified, selection) != nil || (!transfer && len(selection.Categories) == 0) || selection.Networks != nil {
		return errInvalid
	}
	for _, category := range selection.Categories {
		if category != "contacts" && category != "history" && category != "graph" {
			return errInvalid
		}
	}
	db, err := openUnified(filepath.Join(stage, unifiedDB), true)
	if err != nil {
		return err
	}
	defer db.Close()
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	files := make(map[string]bool, len(original.Files))
	archive := store.CurrentArchiveImport{Transfer: transfer, Origin: original.Unified.OriginID()}
	for _, file := range original.Files {
		files[file.Name] = true
		if file.Name == unifiedDB {
			archive.ID = file.SHA256
		}
	}
	archive.OpenBlob = func(hash string) (io.ReadCloser, error) {
		if !isDigest(hash) {
			return nil, errInvalid
		}
		name := "blobs/" + hash[:2] + "/" + hash
		if !files[name] {
			return nil, errInvalid
		}
		return root.Open(name)
	}
	preview := CurrentArchivePreview{Unsupported: map[string]int64{}}
	for _, row := range original.Unified.Coverage {
		if row.Category == "graph" {
			if includes(selection.Categories, "graph") {
				preview.GraphRows += row.Rows
			}
		} else if row.Category != "contacts" && row.Category != "history" {
			preview.Unsupported[row.Category] += row.Rows
		} else if row.CarriedRows > 0 {
			preview.Unsupported["carried_"+row.Category] += row.CarriedRows
		}
	}
	if err = countCurrentArchiveRemainders(ctx, db, selection, preview.Unsupported); err != nil {
		return err
	}
	if transfer {
		delete(preview.Unsupported, "account_records")
		if err = db.QueryRowContext(ctx, `SELECT count(*) FROM accounts WHERE network<>'muxai'`).Scan(&preview.Accounts); err != nil {
			return err
		}
		query := `SELECT network,account_id,kind,provider_id,'' FROM accounts WHERE network<>'muxai' ORDER BY account_id`
		if original.Unified.Version >= 5 {
			query = `SELECT a.network,a.account_id,a.kind,a.provider_id,coalesce(l.label,'')
				FROM accounts a LEFT JOIN account_labels l ON l.account_id=a.account_id AND l.network=a.network
				WHERE a.network<>'muxai' ORDER BY a.account_id`
		}
		archive.Accounts = archiveRows(ctx, db, query,
			func(row *sql.Rows, value *store.CurrentArchiveAccount) error {
				return row.Scan(&value.Network, &value.SourceID, &value.Kind, &value.ProviderID, &value.Label)
			})
	}

	if includes(selection.Categories, "contacts") {
		var withoutIdentity int64
		if err = db.QueryRowContext(ctx, currentArchiveContactCounts).Scan(&preview.Contacts, &withoutIdentity); err != nil {
			return err
		}
		if withoutIdentity > 0 {
			preview.Unsupported["people_without_identity"] = withoutIdentity
		}
		archive.Contacts = currentArchiveContacts(ctx, db, original.Unified.Version)
		if transfer && original.Unified.Version >= 6 {
			if err = setArchiveContactDecisions(ctx, db, "", &preview, &archive); err != nil {
				return err
			}
		}
	}
	if includes(selection.Categories, "history") {
		if err = db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM conversations WHERE id>0 AND native_id<>''),
			count(*), coalesce(sum(m.attachment<>''),0), coalesce(sum(m.attachment_unavailable),0)`+currentArchiveMessagesFrom).
			Scan(&preview.Conversations, &preview.Items, &preview.Attachments, &preview.Unavailable); err != nil {
			return err
		}
		setArchiveHistory(ctx, db, "", &archive)
		if err = db.QueryRowContext(ctx, "SELECT count(*)"+currentArchiveMembersFrom).Scan(&preview.Members); err != nil {
			return err
		}
		if err = db.QueryRowContext(ctx, "SELECT count(*)"+currentArchiveParticipantsFrom).Scan(&preview.Participants); err != nil {
			return err
		}
	}
	if preview.GraphRows > 0 {
		archive.Graph = currentArchiveGraph(ctx, db, original.Unified.Version)
		if transfer {
			for row, err := range archive.Graph {
				if err != nil {
					return err
				}
				if archiveMapEvidence(row) {
					preview.MapRows++
				}
			}
		}
	}
	if transfer && original.Unified.Version >= 2 {
		archive.Carried, err = currentCarriedArchives(ctx, db, archive, *original.Unified, selection, &preview)
		if err != nil {
			return err
		}
	}
	return use(preview, archive)
}

// Count portable metadata that has no current-library view and records that
// lack the source keys required by the projections below.
func countCurrentArchiveRemainders(ctx context.Context, db *sql.DB, selection UnifiedSelection, counts map[string]int64) error {
	countsByTable := []struct{ category, label, query string }{
		{"contacts", "account_records", "SELECT count(*) FROM accounts"},
		{"contacts", "directory_links", "SELECT count(*) FROM directory_links"},
		{"contacts", "identities_without_source_id", "SELECT count(*) FROM identities WHERE id<=0 OR native_id=''"},
		{"history", "conversation_memberships", "SELECT (SELECT count(*) FROM conversation_members) - (SELECT count(*)" + currentArchiveMembersFrom + ")"},
		{"history", "message_participants", "SELECT (SELECT count(*) FROM message_participants) - (SELECT count(*)" + currentArchiveParticipantsFrom + ")"},
		{"history", "conversations_without_source_id", "SELECT count(*) FROM conversations WHERE id<=0 OR native_id=''"},
		{"history", "messages_without_usable_source", "SELECT (SELECT count(*) FROM messages) - (SELECT count(*)" +
			currentArchiveMessagesFrom + ")"},
	}
	for _, row := range countsByTable {
		if !includes(selection.Categories, row.category) {
			continue
		}
		var count int64
		if err := db.QueryRowContext(ctx, row.query).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			counts[row.label] = count
		}
	}
	return nil
}

func currentArchiveGraph(ctx context.Context, db *sql.DB, version int) iter.Seq2[store.CurrentArchiveGraphRecord, error] {
	return func(yield func(store.CurrentArchiveGraphRecord, error) bool) {
		for _, table := range unifiedSchemaTables(version) {
			if table.category != "graph" {
				continue
			}
			name, origin, key := table.name, "''", table.key
			if uncarried, carried := strings.CutPrefix(name, "carried_"); carried {
				name, origin = uncarried, "archive_id"
				key = strings.TrimPrefix(key, "archive_id, ")
			}
			var fields []string
			for _, column := range strings.Split(table.columnNames(), ", ") {
				if column != "archive_id" {
					fields = append(fields, "'"+column+"'", column)
				}
			}
			query := "SELECT " + origin + ",json_array(" + key + "),json_object(" + strings.Join(fields, ",") + ") FROM " +
				table.name + " ORDER BY " + table.key
			if table.name == "graph_entities" {
				query = `WITH names AS MATERIALIZED (
					SELECT i.network||'/'||i.native_id AS anchor,max(i.name) AS name
					FROM identities i WHERE i.name<>'' AND i.native_id<>'' GROUP BY anchor HAVING count(*)=1
				) SELECT '',json_array(g.id),json_object('network',g.network,'id',g.id,'kind',g.kind,
					'key',g.key,'label',g.label,'display_name',coalesce(nullif(g.label,''),n.name,''))
					FROM graph_entities g LEFT JOIN names n ON g.kind='identity' AND n.anchor=g.key ORDER BY g.id`
			}
			for value, err := range archiveRows(ctx, db, query, func(row *sql.Rows, value *store.CurrentArchiveGraphRecord) error {
				value.Table = name
				return row.Scan(&value.Origin, &value.Key, &value.Data)
			}) {
				if !yield(value, err) || err != nil {
					return
				}
			}
		}
	}
}

const currentArchiveMessagesFrom = ` FROM messages m JOIN conversations c ON c.id=m.conversation_id
	LEFT JOIN identities i ON i.id=m.sender_id WHERE c.id>0 AND c.native_id<>'' AND m.id>0 AND m.native_id<>'' AND m.kind IN ('message','email')`

const currentArchiveMembersFrom = ` FROM conversation_members r JOIN conversations c ON c.id=r.conversation_id
	WHERE c.id>0 AND c.native_id<>'' AND r.identity_id>0`

const currentArchiveParticipantsFrom = ` FROM message_participants r JOIN messages m ON m.id=r.message_id
	JOIN conversations c ON c.id=m.conversation_id
	WHERE c.id>0 AND c.native_id<>'' AND m.id>0 AND m.native_id<>'' AND m.kind IN ('message','email')
		AND r.identity_id>0 AND r.role IN ('from','to','cc','bcc')`

// A saved merged person keeps its portable grouping. An identity without such a row remains
// useful as its own contact. The signed-ID ranges cannot collide within one archive.
const currentArchiveContactsCTE = `WITH first_person AS MATERIALIZED (
	SELECT l.identity_id,min(l.person_id) AS person_id
	FROM person_identities l JOIN people p ON p.id=l.person_id
	WHERE l.person_id>0 GROUP BY l.identity_id
), seats AS (
	SELECT i.*,coalesce(p.person_id, -i.id) AS contact_id
	FROM identities i LEFT JOIN first_person p ON p.identity_id=i.id
	WHERE i.id>0 AND i.native_id<>''
) `

// Both counts use one set of contact IDs. Each seat has a non-null ID.
const currentArchiveContactCounts = currentArchiveContactsCTE + `, contacts AS MATERIALIZED (
	SELECT DISTINCT contact_id FROM seats
) SELECT (SELECT count(*) FROM contacts),
	(SELECT count(*) FROM people WHERE id NOT IN (SELECT contact_id FROM contacts))`

func currentArchiveContacts(ctx context.Context, db *sql.DB, version int) iter.Seq2[store.CurrentArchiveContact, error] {
	return scopedArchiveContacts(ctx, db, version, "", currentArchiveContactsCTE)
}

func archiveContactSeats(version int) string {
	if version < 6 {
		return currentArchiveContactsCTE
	}
	return currentArchiveContactsCTE + `, eligible_seats AS (
		SELECT * FROM seats WHERE NOT EXISTS (SELECT 1 FROM contact_superseded s WHERE s.contact_id=seats.contact_id)
	)`
}

func currentArchiveContactFields(version int) string {
	fields := `SELECT k.identity_id,k.kind,k.value FROM identity_keys k WHERE k.kind IN ('email','phone','username')`
	if version >= 4 {
		fields += ` UNION SELECT i.id,c.value->>'$.kind',c.value->>'$.value' FROM seats i JOIN contact_details c
			ON c.scope='person:'||i.network||'/'||i.native_id AND json_valid(c.value)
			UNION SELECT d.identity_id,j.value->>'$.kind',j.value->>'$.value' FROM device_contact_details d,
			json_each(CASE WHEN json_valid(d.details) THEN d.details ELSE '[]' END) j WHERE j.type='object'`
	}
	return fields
}

func scopedArchiveContacts(ctx context.Context, db *sql.DB, version int, prefix, seats string) iter.Seq2[store.CurrentArchiveContact, error] {
	fields := currentArchiveContactFields(version)
	table := "seats"
	if seats != currentArchiveContactsCTE {
		table = "eligible_seats"
	}
	return archiveRows(ctx, db, prependArchiveScope(prefix, seats)+`, all_fields AS (`+fields+`), identity_fields AS (
		SELECT identity_id,json_group_array(json_object('kind',kind,'value',value) ORDER BY kind,value) AS fields
		FROM all_fields WHERE length(kind) BETWEEN 1 AND 64 AND length(value) BETWEEN 1 AND 4096 GROUP BY identity_id
	) SELECT i.contact_id,coalesce(p.name,min(i.name)),json_group_array(json_object('SourceID',i.id,'Network',i.network,
		'NativeID',i.native_id,'Name',i.name,'Fields',json(coalesce(f.fields,'[]'))) ORDER BY i.id)
	FROM `+table+` i LEFT JOIN people p ON p.id=i.contact_id LEFT JOIN identity_fields f ON f.identity_id=i.id
	GROUP BY i.contact_id ORDER BY i.contact_id`, func(row *sql.Rows, value *store.CurrentArchiveContact) error {
		var identities string
		if err := row.Scan(&value.SourceID, &value.Name, &identities); err != nil {
			return err
		}
		return json.Unmarshal([]byte(identities), &value.Identities)
	})
}

func archiveRows[T any](ctx context.Context, db *sql.DB, query string, scan func(*sql.Rows, *T) error) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			yield(zero, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var value T
			if err := scan(rows, &value); err != nil {
				yield(zero, err)
				return
			}
			if !yield(value, nil) {
				return
			}
		}
		if err = rows.Err(); err != nil {
			yield(zero, err)
		}
	}
}

func archiveMapEvidence(row store.CurrentArchiveGraphRecord) bool {
	switch row.Table {
	case "graph_claims":
		var fields struct{ Predicate, Status string }
		return json.Unmarshal([]byte(row.Data), &fields) == nil && fields.Status == "active" &&
			(fields.Predicate == "located_in" || fields.Predicate == "lives_at" || fields.Predicate == "lives_in")
	case "graph_edits":
		var fields struct{ Kind string }
		return json.Unmarshal([]byte(row.Data), &fields) == nil && fields.Kind == "location"
	}
	return false
}
