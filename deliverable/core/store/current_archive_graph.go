package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

const currentArchiveGraphSchema = `
CREATE TABLE IF NOT EXISTS most_current_archive_graph (
	id INTEGER PRIMARY KEY,
	archive_id TEXT NOT NULL REFERENCES most_current_archive(id) ON DELETE CASCADE,
	origin TEXT NOT NULL,
	record_type TEXT NOT NULL,
	record_key TEXT NOT NULL,
	data TEXT NOT NULL,
	UNIQUE (archive_id, origin, record_type, record_key)
);
CREATE INDEX IF NOT EXISTS most_current_archive_graph_kind_idx ON most_current_archive_graph(record_type,id);
CREATE INDEX IF NOT EXISTS most_current_archive_graph_subject_idx ON most_current_archive_graph
	(archive_id,origin,json_extract(data,'$.subject'),id) WHERE record_type='graph_claims';
`

func applyCurrentArchiveGraph(ctx context.Context, tx *sql.Tx, archive CurrentArchiveImport, receipt *CurrentArchiveReceipt) error {
	if archive.Graph == nil {
		return nil
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO most_current_archive_graph
		(archive_id,origin,record_type,record_key,data) VALUES (?,?,?,?,?)
		ON CONFLICT (archive_id,origin,record_type,record_key) DO NOTHING`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for record, err := range archive.Graph {
		if err != nil {
			return err
		}
		if record.Origin != "" && !ValidCurrentArchiveHash(record.Origin) ||
			!validArchiveGraphTable(record.Table) || len(record.Key) < 3 || record.Key[0] != '[' ||
			record.Data == "" || record.Data[0] != '{' || !json.Valid([]byte(record.Key)) || !json.Valid([]byte(record.Data)) {
			return ErrCurrentArchive
		}
		row, err := insert.ExecContext(ctx, archive.ID, record.Origin, record.Table, record.Key, record.Data)
		if err != nil {
			return err
		}
		affected, err := row.RowsAffected()
		if err != nil {
			return err
		}
		receipt.GraphRowsAdded += affected
	}
	return nil
}

type CurrentArchiveGraphEntity struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	ImportedAt int64  `json:"imported_at"`
}

type CurrentArchiveGraphFact struct {
	ID        int64  `json:"id"`
	Predicate string `json:"predicate"`
	Related   string `json:"related"`
	Method    string `json:"method"`
	Status    string `json:"status"`
}

const archiveGraphName = `coalesce(nullif(json_extract(e.data,'$.display_name'),''),nullif(json_extract(e.data,'$.label'),''),'')`

func (s *Store) CurrentArchiveGraph(ctx context.Context, profileID string, after int64, limit int, query string) (CurrentArchivePage[CurrentArchiveGraphEntity], error) {
	owner, all, pageSize := currentArchiveScope(profileID, limit)
	return archiveGraphPage(ctx, s.queryer(), `
		SELECT e.id,`+archiveGraphName+`,coalesce(json_extract(e.data,'$.kind'),''),a.imported_ts
		FROM most_current_archive_graph e JOIN most_current_archive a ON a.id=e.archive_id
		WHERE e.record_type='graph_entities' AND (? OR a.profile_id=?) AND e.id>?
		AND (?='' OR instr(lower(`+archiveGraphName+`),lower(?))>0) ORDER BY e.id LIMIT ?`,
		pageSize, func(rows *sql.Rows, e *CurrentArchiveGraphEntity) (int64, error) {
			err := rows.Scan(&e.ID, &e.Name, &e.Kind, &e.ImportedAt)
			return e.ID, err
		}, all, owner, after, query, query, pageSize+1)
}

func (s *Store) CurrentArchiveGraphFacts(ctx context.Context, profileID string, entity, after int64, limit int) (CurrentArchivePage[CurrentArchiveGraphFact], error) {
	owner, all, pageSize := currentArchiveScope(profileID, limit)
	return archiveGraphPage(ctx, s.queryer(), `
		SELECT c.id,coalesce(json_extract(c.data,'$.predicate'),''),`+archiveGraphName+`,
			coalesce(json_extract(c.data,'$.method'),''),coalesce(json_extract(c.data,'$.status'),'')
		FROM most_current_archive_graph node JOIN most_current_archive a ON a.id=node.archive_id
		JOIN most_current_archive_graph c ON c.archive_id=node.archive_id AND c.origin=node.origin
			AND c.record_type='graph_claims' AND json_extract(c.data,'$.subject')=json_extract(node.data,'$.id')
		LEFT JOIN most_current_archive_graph e ON e.archive_id=c.archive_id AND e.origin=c.origin
			AND e.record_type='graph_entities' AND e.record_key=json_array(json_extract(c.data,'$.object'))
		WHERE node.id=? AND node.record_type='graph_entities' AND (? OR a.profile_id=?) AND c.id>?
		ORDER BY c.id LIMIT ?`,
		pageSize, func(rows *sql.Rows, f *CurrentArchiveGraphFact) (int64, error) {
			err := rows.Scan(&f.ID, &f.Predicate, &f.Related, &f.Method, &f.Status)
			return f.ID, err
		}, entity, all, owner, after, pageSize+1)
}

func archiveGraphPage[T any](ctx context.Context, db readQueryer, query string, size int,
	decode func(*sql.Rows, *T) (int64, error), args ...any,
) (CurrentArchivePage[T], error) {
	out := CurrentArchivePage[T]{Rows: []T{}}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var last int64
	for rows.Next() {
		if len(out.Rows) == size {
			out.Next = last
			break
		}
		var item T
		last, err = decode(rows, &item)
		if err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, item)
	}
	return out, rows.Err()
}

func validArchiveGraphTable(table string) bool {
	switch table {
	case "graph_entities", "graph_observations", "graph_claims", "graph_evidence", "graph_claim_links", "graph_edits":
		return true
	default:
		return false
	}
}
