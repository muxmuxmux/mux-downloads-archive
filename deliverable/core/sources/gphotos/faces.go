package gphotos

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"most/core/store"
)

// Pictures for Google Photos people (google-photos.md "Every Google Photos name is a person"): a
// person with no picture at all gets one cut from a phone photo of them. The app runs face
// detection on the device, picks the photo and the crop by the rule in google-photos.md (a solo
// photo's face, else a group photo with a single face found, else the group photo with the fewest
// people as a whole) and hands back the crop.

// soloCandidates and groupCandidates bound the photos offered per person and run.
const (
	soloCandidates  = 4
	groupCandidates = 6
)

// FaceCandidate is one phone photo of the person: Tagged is how many people are tagged in it,
// Taken when it was taken (Unix milliseconds), and Claimed whether another person's picture was already
// cut from one face of it, so it gives no one else a face, though it may still be a group picture.
type FaceCandidate struct {
	PhotoID int64  `json:"photo_id"`
	URI     string `json:"uri"`
	Tagged  int    `json:"tagged"`
	Taken   int64  `json:"taken"`
	Claimed bool   `json:"claimed,omitempty"`
}

// FaceJob is one person to give a picture: their Google Photos identity and the photos to look at.
// URI is the first candidate.
type FaceJob struct {
	PersonID   int64           `json:"person_id"`
	NativeID   string          `json:"native_id"`
	URI        string          `json:"uri"`
	Candidates []FaceCandidate `json:"candidates"`
}

// FaceStats counts the people with only a Google Photos name and no picture (counts only, for the
// log): with a phone photo where they are the only person tagged, with only group photos on the
// phone, and with no photo on the phone at all.
type FaceStats struct {
	NoPicture int `json:"no_picture"`
	Solo      int `json:"solo"`
	MultiOnly int `json:"multi_only"`
	NoLocal   int `json:"no_local"`
}

// FacesNeeded lists up to limit people with a Google Photos name and no picture of their own (none,
// or only an automatic sender logo), each with the
// phone photos to look at: the newest few with them tagged alone, then the group photos with the
// fewest people tagged, newest first. Every person with a photo on the phone gets a job, since the
// group photo with the fewest people is the last resort and always gives a picture.
func FacesNeeded(ctx context.Context, st *store.Store, limit int) ([]FaceJob, FaceStats, error) {
	var stats FaceStats
	if limit <= 0 {
		limit = 20
	}
	claimed, err := claimedFacePhotos(ctx, st)
	if err != nil {
		return nil, stats, err
	}
	rows, err := st.DB.QueryContext(ctx, `SELECT pr.id, i.native_id,
			NOT EXISTS (SELECT 1 FROM most_person_identity o JOIN most_identity oi ON oi.id = o.identity_id
				WHERE o.person_id = pr.id AND oi.network <> ?)
		FROM most_identity i JOIN most_person_identity pi ON pi.identity_id = i.id JOIN most_person pr ON pr.id = pi.person_id
		WHERE i.network = ? AND i.avatar = '' AND pr.is_self = 0
			AND (pr.avatar = '' OR EXISTS (SELECT 1 FROM most_sender_logo l WHERE l.blob = pr.avatar AND l.blob <> ''))
		ORDER BY pr.id, i.id`, Network, Network)
	if err != nil {
		return nil, stats, err
	}
	type need struct {
		personID int64
		native   string
		only     bool
		skip     map[int64]bool
	}
	var needs []need
	for rows.Next() {
		var n need
		if err = rows.Scan(&n.personID, &n.native, &n.only); err != nil {
			rows.Close()
			return nil, stats, err
		}
		needs = append(needs, n)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, stats, err
	}
	out := []FaceJob{}
	for _, n := range needs {
		photos, err := localPhotosOf(ctx, st.DB, n.native)
		if err != nil {
			return nil, stats, err
		}
		// Photos the user shuffled away are skipped, unless that leaves none.
		if n.skip, err = faceSkips(ctx, st.DB, n.native); err != nil {
			return nil, stats, err
		}
		if kept := slices.DeleteFunc(slices.Clone(photos), func(p FaceCandidate) bool { return n.skip[p.PhotoID] }); len(kept) > 0 {
			photos = kept
		}
		job := FaceJob{PersonID: n.personID, NativeID: n.native}
		soloN, groupN := 0, 0
		for _, p := range photos {
			if p.Tagged <= 1 {
				soloN++
				if soloN <= soloCandidates {
					job.Candidates = append(job.Candidates, p)
				}
			} else {
				groupN++
				if groupN <= groupCandidates {
					p.Claimed = claimed[p.PhotoID]
					job.Candidates = append(job.Candidates, p)
				}
			}
		}
		if n.only {
			stats.NoPicture++
			switch {
			case soloN > 0:
				stats.Solo++
			case groupN > 0:
				stats.MultiOnly++
			default:
				stats.NoLocal++
			}
		}
		if len(job.Candidates) > 0 && len(out) < limit {
			job.URI = job.Candidates[0].URI
			out = append(out, job)
		}
	}
	return out, stats, nil
}

// localPhotosOf lists the person's photos matched on the phone (no videos): the ones with them
// tagged alone first, then by fewest people tagged, newest first.
func localPhotosOf(ctx context.Context, db *sql.DB, native string) ([]FaceCandidate, error) {
	rows, err := db.QueryContext(ctx, `SELECT p.id, p.local_uri, p.taken_ts,
			(SELECT COUNT(*) FROM most_gphotos_tag t2 WHERE t2.photo_id = p.id) AS n
		FROM most_gphotos_photo p JOIN most_gphotos_tag t ON t.photo_id = p.id
		WHERE t.name_key = ? AND p.local_uri <> '' AND p.local_uri NOT LIKE '%/video/%'
		ORDER BY n, p.taken_ts DESC, p.id`, native)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FaceCandidate
	for rows.Next() {
		var c FaceCandidate
		if err = rows.Scan(&c.PhotoID, &c.URI, &c.Taken, &c.Tagged); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// claimedFacePhotos are the photos some Google Photos identity's picture was cut from one face of:
// a face in a group photo gives at most one person a picture.
func claimedFacePhotos(ctx context.Context, st *store.Store) (map[int64]bool, error) {
	rows, err := st.DB.QueryContext(ctx, `SELECT json_extract(extra, '$.face_photo') FROM most_identity
		WHERE network = ? AND json_valid(extra) AND json_extract(extra, '$.face_photo') IS NOT NULL`, Network)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// SetFace stores a face crop (an avatar URI already in the blob store) as the Google Photos
// identity's picture. photoID is the photo whose face it is, which no other person's picture may
// use (0 for a whole group photo); sourceID is the photo it came from either way (0 when unknown),
// for Shuffle. It never replaces a picture the identity has.
func SetFace(ctx context.Context, st *store.Store, nativeID, avatar string, photoID, sourceID int64) (bool, error) {
	var id int64
	var cur string
	if err := st.DB.QueryRowContext(ctx, `SELECT id, avatar FROM most_identity WHERE network = ? AND native_id = ?`, Network, nativeID).
		Scan(&id, &cur); err != nil {
		return false, err
	}
	if cur != "" {
		return false, nil
	}
	if photoID != 0 {
		if _, err := st.DB.ExecContext(ctx, `UPDATE most_identity SET extra = json_set(CASE WHEN json_valid(extra) THEN extra ELSE '{}' END, '$.face_photo', ?)
			WHERE id = ?`, photoID, id); err != nil {
			return false, err
		}
	}
	if sourceID == 0 {
		sourceID = photoID
	}
	if sourceID != 0 {
		if _, err := st.DB.ExecContext(ctx, `UPDATE most_identity SET extra = json_set(CASE WHEN json_valid(extra) THEN extra ELSE '{}' END, '$.face_source', ?)
			WHERE id = ?`, sourceID, id); err != nil {
			return false, err
		}
	}
	return true, st.SetIdentityAvatar(ctx, id, avatar)
}

// faceSkips are the photos Shuffle took the identity's picture from before.
func faceSkips(ctx context.Context, db *sql.DB, nativeID string) (map[int64]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT CAST(j.value AS INTEGER) FROM most_identity i, json_each(
			CASE WHEN json_valid(i.extra) AND json_type(i.extra, '$.face_skip') = 'array' THEN json_extract(i.extra, '$.face_skip') ELSE '[]' END) j
		WHERE i.network = ? AND i.native_id = ?`, Network, nativeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ShuffleFace drops the automatic Google Photos picture of a person's Google Photos identities so
// the face pass picks another photo (google-photos.md "Every Google Photos name is a person"): the
// photo it came from is skipped from now on, and once every photo of them has been skipped the
// skips start over. It reports whether a picture was dropped.
func ShuffleFace(ctx context.Context, st *store.Store, personID int64) (bool, error) {
	rows, err := st.DB.QueryContext(ctx, `SELECT i.id, i.native_id,
			COALESCE(CASE WHEN json_valid(i.extra) THEN COALESCE(json_extract(i.extra, '$.face_source'), json_extract(i.extra, '$.face_photo')) END, 0)
		FROM most_identity i JOIN most_person_identity pi ON pi.identity_id = i.id
		WHERE pi.person_id = ? AND i.network = ? AND i.avatar <> ''`, personID, Network)
	if err != nil {
		return false, err
	}
	type face struct {
		id     int64
		native string
		source int64
	}
	var faces []face
	for rows.Next() {
		var f face
		if err = rows.Scan(&f.id, &f.native, &f.source); err != nil {
			rows.Close()
			return false, err
		}
		faces = append(faces, f)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, err
	}
	for _, f := range faces {
		skip, err := faceSkips(ctx, st.DB, f.native)
		if err != nil {
			return false, err
		}
		if f.source != 0 {
			skip[f.source] = true
		}
		photos, err := localPhotosOf(ctx, st.DB, f.native)
		if err != nil {
			return false, err
		}
		all := len(photos) > 0
		for _, p := range photos {
			if !skip[p.PhotoID] {
				all = false
				break
			}
		}
		ids := []int64{}
		if !all {
			for id := range skip {
				ids = append(ids, id)
			}
			slices.Sort(ids)
		}
		raw, err := json.Marshal(ids)
		if err != nil {
			return false, err
		}
		if _, err = st.DB.ExecContext(ctx, `UPDATE most_identity SET extra = json_remove(json_set(
				CASE WHEN json_valid(extra) THEN extra ELSE '{}' END, '$.face_skip', json(?)), '$.face_photo', '$.face_source')
			WHERE id = ?`, string(raw), f.id); err != nil {
			return false, err
		}
		if err = st.SetIdentityAvatar(ctx, f.id, ""); err != nil {
			return false, err
		}
	}
	return len(faces) > 0, nil
}
