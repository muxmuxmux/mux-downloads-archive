package people

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"most/core/store"
)

// addLinkedInArchiveKeys adds only links proven for the account that imported the record.
func addLinkedInArchiveKeys(ctx context.Context, db *sql.DB, snap *snapshot) error {
	rows, err := db.QueryContext(ctx, `SELECT account_id, slug, identity_id FROM most_linkedin_archive_match`)
	if err != nil {
		return err
	}
	matches := map[[2]string]int64{}
	for rows.Next() {
		var owner, slug string
		var id int64
		if err = rows.Scan(&owner, &slug, &id); err != nil {
			rows.Close()
			return err
		}
		matches[[2]string{store.FileImportAccountID(owner), slug}] = id
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(matches) == 0 {
		return err
	}
	rows, err = db.QueryContext(ctx, `
		SELECT i.id,s.account_id,COALESCE(json_extract(i.extra,'$.export_url'),'')
		FROM most_identity i JOIN most_identity_source s ON s.identity_id=i.id
		WHERE i.network='linkedin' AND i.native_id LIKE 'owner/%' AND s.origin='directory'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var source, rawURL string
		if err = rows.Scan(&id, &source, &rawURL); err != nil {
			return err
		}
		slug := store.LinkedInProfileSlug(rawURL)
		peer, ok := matches[[2]string{source, slug}]
		peerIndex, hasPeer := snap.byID[peer]
		i, hasEntry := snap.byID[id]
		if slug == "" || !ok || !hasPeer || !hasEntry {
			continue
		}
		key := "linkedin-archive:" + strconv.FormatInt(peer, 10)
		snap.idents[i].Keys = append(snap.idents[i].Keys, key)
		snap.idents[peerIndex].Keys = append(snap.idents[peerIndex].Keys, key)
	}
	return rows.Err()
}

// LinkedIn account-scoped archive rows now belong to LinkedIn. Old merge operations still
// identify the same rows by their original refs.
func normalizeArchiveRef(ref Ref) Ref {
	if ref.Network == store.LinkedInExportNetwork && strings.HasPrefix(ref.NativeID, "owner/") {
		ref.Network = "linkedin"
	}
	return ref
}

// addLinkedInProfileLinks links a live LinkedIn identity to the imported connection of the same
// account whose profile URL has the identity's public profile slug, when exactly one of each has
// it (data-exports.md "File imports"). Names are never compared.
func addLinkedInProfileLinks(ctx context.Context, db *sql.DB, snap *snapshot) error {
	rows, err := db.QueryContext(ctx, `
		SELECT i.id, i.native_id, s.account_id, s.origin,
			COALESCE(CASE WHEN json_valid(i.extra) THEN json_extract(i.extra, '$.handle') END, ''),
			COALESCE(CASE WHEN json_valid(i.extra) THEN json_extract(i.extra, '$.export_url') END, '')
		FROM most_identity i JOIN most_identity_source s ON s.identity_id = i.id
		WHERE i.network = 'linkedin'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	importPrefix := store.FileImportAccountID("")
	type key [2]string // live account, slug
	add := func(m map[key]map[int]bool, k key, i int) {
		if m[k] == nil {
			m[k] = map[int]bool{}
		}
		m[k][i] = true
	}
	liveSlug, importSlug := map[key]map[int]bool{}, map[key]map[int]bool{}
	for rows.Next() {
		var id int64
		var nativeID, account, origin, handle, exportURL string
		if err = rows.Scan(&id, &nativeID, &account, &origin, &handle, &exportURL); err != nil {
			return err
		}
		i, ok := snap.byID[id]
		if !ok {
			continue
		}
		if strings.HasPrefix(nativeID, "owner/") {
			owner, imported := strings.CutPrefix(account, importPrefix)
			if !imported || origin != store.OriginDirectory {
				continue
			}
			if slug := store.LinkedInProfileSlug(exportURL); slug != "" {
				add(importSlug, key{owner, slug}, i)
			}
			continue
		}
		if slug := linkedInPublicSlug(handle, nativeID); slug != "" {
			add(liveSlug, key{account, slug}, i)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for k, imported := range importSlug {
		live := liveSlug[k]
		if len(imported) != 1 || len(live) != 1 {
			continue
		}
		for l := range live {
			linkKey := "linkedin-profile:" + strconv.FormatInt(snap.idents[l].ID, 10)
			snap.idents[l].Keys = append(snap.idents[l].Keys, linkKey)
			for i := range imported {
				snap.idents[i].Keys = append(snap.idents[i].Keys, linkKey)
			}
		}
	}
	return nil
}

// linkedInPublicSlug is a live identity's public profile slug from its handle: letters, digits,
// "-" and "_", lowercased. A handle that is the member ID is not a public slug.
func linkedInPublicSlug(handle, nativeID string) string {
	handle = strings.TrimSpace(handle)
	if decoded, err := url.PathUnescape(handle); err == nil {
		handle = decoded
	}
	if handle == "" || len(handle) > 300 || strings.EqualFold(handle, nativeID) {
		return ""
	}
	for _, r := range handle {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' {
			return ""
		}
	}
	return strings.ToLower(handle)
}
