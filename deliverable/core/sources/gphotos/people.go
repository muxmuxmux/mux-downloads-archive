package gphotos

import (
	"context"

	"most/core/store"
)

// The Google Photos people list (google-photos.md "Photos with a person", the rail's entry): every
// person with a Google Photos name, merged or not, with their photos in numbers.

// PhotoPersonRow is one person of the list.
type PhotoPersonRow struct {
	PersonID int64  `json:"person_id"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar,omitempty"`
	Photos   int    `json:"photos"`
	First    int64  `json:"first"`
	Last     int64  `json:"last"`
	TopPlace string `json:"top_place,omitempty"`
}

// PhotoPeople lists the Google Photos people, by photo count, most recent or name.
func PhotoPeople(ctx context.Context, st *store.Store, sortBy string) ([]PhotoPersonRow, error) {
	order := `photos DESC, pr.display_name`
	switch sortBy {
	case "recent":
		order = `last DESC`
	case "name":
		order = `pr.display_name COLLATE NOCASE`
	}
	rows, err := st.DB.QueryContext(ctx, `SELECT pr.id, pr.display_name, pr.avatar, COUNT(DISTINCT p.id) AS photos,
			MIN(p.taken_ts), MAX(p.taken_ts) AS last,
			COALESCE((SELECT p2.city FROM most_gphotos_photo p2 JOIN most_gphotos_tag t2 ON t2.photo_id = p2.id
				JOIN most_identity i2 ON i2.network = 'gphotos' AND i2.native_id = t2.name_key
				JOIN most_person_identity pi2 ON pi2.identity_id = i2.id
				WHERE pi2.person_id = pr.id AND p2.city <> '' GROUP BY p2.city ORDER BY COUNT(*) DESC, p2.city LIMIT 1), '')
		FROM most_gphotos_tag t JOIN most_gphotos_photo p ON p.id = t.photo_id
		JOIN most_identity i ON i.network = 'gphotos' AND i.native_id = t.name_key
		JOIN most_person_identity pi ON pi.identity_id = i.id JOIN most_person pr ON pr.id = pi.person_id
		WHERE pr.is_self = 0 GROUP BY pr.id ORDER BY `+order)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PhotoPersonRow{}
	for rows.Next() {
		var r PhotoPersonRow
		if err = rows.Scan(&r.PersonID, &r.Name, &r.Avatar, &r.Photos, &r.First, &r.Last, &r.TopPlace); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SearchName is the recorded name of a Photos identity and the person it actually belongs to.
type SearchName struct {
	PersonID int64
	Name     string
	HasChat  bool
}

// SearchNames reads imported identities, including older rows without provenance.
func SearchNames(ctx context.Context, st *store.Store) ([]SearchName, error) {
	rows, err := st.DB.QueryContext(ctx, `SELECT p.id, i.display_name, EXISTS (
			SELECT 1 FROM most_conversation c WHERE c.thread_kind = 'person' AND c.thread_person_id = p.id)
		FROM most_identity i
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person p ON p.id = pi.person_id
		WHERE i.network = ? AND p.is_self = 0 AND i.display_name <> ''
		AND EXISTS (SELECT 1 FROM most_account a WHERE a.id = ? AND a.network = i.network AND a.state <> 'LOGGED_OUT')
		ORDER BY i.id`, Network, AccountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SearchName
	for rows.Next() {
		var n SearchName
		if err := rows.Scan(&n.PersonID, &n.Name, &n.HasChat); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
