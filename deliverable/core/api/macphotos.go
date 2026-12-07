package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"most/core/store"
)

const (
	macPhotosNetwork    = "macphotos"
	macPhotosAccount    = macPhotosNetwork + ":device"
	macPhotoIDPrefix    = macPhotosNetwork + ":"
	macPhotoAssetPrefix = "asset/"
	macPhotoBatchLimit  = 500
	macPhotoIDBytes     = 1024
	// Milliseconds in years 1–9999, with a sentinel that puts undated assets last.
	macPhotoDateMin = -62135596800000
	macPhotoDateMax = 253402300799999
	macPhotoUndated = macPhotoDateMin - 1

	macPhotoActiveScan   = "scan/active"
	macPhotoAcceptedScan = "scan/accepted/"
)

type macPhotoAsset struct {
	ID             string `json:"id"`
	MediaType      string `json:"media_type"`
	CreationMS     *int64 `json:"creation_ms,omitempty"`
	ModificationMS *int64 `json:"modification_ms,omitempty"`
	Width          *int   `json:"width"`
	Height         *int   `json:"height"`
}

type macPhotoPageRequest struct {
	After     string `json:"after"`
	Limit     int    `json:"limit"`
	ProfileID string `json:"profile_id"`
}

type macPhotoPage struct {
	Assets     []macPhotoAsset `json:"assets"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

type macPhotoCursor struct {
	CreationMS int64  `json:"ts"`
	ID         string `json:"id"`
	ProfileID  string `json:"profile"`
}

type macPhotoIngestRequest struct {
	Assets   []macPhotoAsset `json:"assets"`
	ScanID   string          `json:"scan_id"`
	Offset   *int            `json:"offset"`
	Coverage string          `json:"coverage"`
}

type macPhotoScan struct {
	ID         string `json:"id"`
	NextOffset int    `json:"next_offset"`
}

var errMacPhotoScan = errors.New("invalid, repeated, or out-of-order Apple Photos scan page")

func validMacPhotoID(id string) bool {
	token, ok := strings.CutPrefix(id, macPhotoIDPrefix)
	if !ok || len(token) == 0 || len(token) > base64.RawURLEncoding.EncodedLen(macPhotoIDBytes) {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && utf8.Valid(decoded) && base64.RawURLEncoding.EncodeToString(decoded) == token
}

func validMacPhotoAsset(asset macPhotoAsset) bool {
	validSize := func(size *int) bool { return size != nil && *size >= 0 && *size <= 100_000 }
	validTime := func(ms *int64) bool { return ms == nil || *ms >= macPhotoDateMin && *ms <= macPhotoDateMax }
	return validMacPhotoID(asset.ID) && (asset.MediaType == "image" || asset.MediaType == "video") &&
		validSize(asset.Width) && validSize(asset.Height) &&
		validTime(asset.CreationMS) && validTime(asset.ModificationMS)
}

func (c *Core) handleMacPhotos(method string, raw json.RawMessage) (any, error) {
	if !c.cfg.MacHost {
		return nil, errors.New("Apple Photos is available on macOS")
	}
	if method == "macphotos.list" {
		p, err := parse[macPhotoPageRequest](raw)
		if err != nil {
			return nil, err
		}
		return c.listMacPhotos(c.ctx, p)
	}
	p, err := parse[macPhotoIngestRequest](raw)
	if err != nil {
		return nil, err
	}
	return c.ingestMacPhotos(c.ctx, p)
}

func (c *Core) ingestMacPhotos(ctx context.Context, req macPhotoIngestRequest) (map[string]int, error) {
	assets := req.Assets
	if assets == nil || len(assets) > macPhotoBatchLimit {
		return nil, errors.New("invalid Apple Photos page")
	}
	seen := make(map[string]bool, len(assets))
	for _, asset := range assets {
		if !validMacPhotoAsset(asset) || seen[asset.ID] {
			return nil, errors.New("invalid or duplicate Apple Photos asset")
		}
		seen[asset.ID] = true
	}

	tx, err := c.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := c.now().UnixMilli()
	account, err := tx.ExecContext(ctx, `INSERT INTO most_account (id, kind, network, remote_name, state, created_ts, updated_ts)
		VALUES (?, 'photos', ?, 'Apple Photos', 'CONNECTED', ?, ?)
		ON CONFLICT(id) DO UPDATE SET state = 'CONNECTED', updated_ts = excluded.updated_ts
		WHERE most_account.network = excluded.network AND most_account.kind = 'photos'
			AND COALESCE(most_account.bridge_id, '') = '' AND most_account.state <> 'CONNECTED'`,
		macPhotosAccount, macPhotosNetwork, now, now)
	if err != nil {
		return nil, err
	}
	var owned bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM most_account WHERE id = ? AND network = ?
		AND kind = 'photos' AND COALESCE(bridge_id, '') = '')`, macPhotosAccount, macPhotosNetwork).Scan(&owned)
	if err != nil {
		return nil, err
	}
	if !owned {
		return nil, errors.New("invalid Apple Photos account")
	}
	scan, err := checkMacPhotoScan(ctx, tx, req)
	if err != nil {
		return nil, err
	}
	changed := false
	for _, asset := range assets {
		payload, err := json.Marshal(asset)
		if err != nil {
			return nil, err
		}
		// An omitted timestamp carries no new value. An older known revision cannot replace a
		// newer one after a retry or a scan whose pages complete out of order.
		result, err := tx.ExecContext(ctx, `INSERT INTO most_source_state (account_id, key, value) VALUES (?, ?, ?)
			ON CONFLICT (account_id, key) DO UPDATE SET value = json_patch(most_source_state.value, excluded.value)
			WHERE NOT COALESCE(json_extract(excluded.value, '$.modification_ms') <
				json_extract(most_source_state.value, '$.modification_ms'), 0)
			  AND most_source_state.value <> json_patch(most_source_state.value, excluded.value)`,
			macPhotosAccount, macPhotoAssetPrefix+asset.ID, string(payload))
		if err != nil {
			return nil, err
		}
		if n, _ := result.RowsAffected(); n > 0 {
			changed = true
		}
	}
	if scan != nil {
		retired, err := finishMacPhotoScan(ctx, tx, req, *scan)
		if err != nil {
			return nil, err
		}
		changed = changed || retired
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if n, _ := account.RowsAffected(); n > 0 {
		c.publishAccount(macPhotosAccount)
	}
	if changed {
		c.publish(map[string]any{"type": "macphotos.changed", "account_id": macPhotosAccount})
	}
	return map[string]int{"count": len(assets)}, nil
}

func checkMacPhotoScan(ctx context.Context, tx *sql.Tx, req macPhotoIngestRequest) (*macPhotoScan, error) {
	if req.ScanID == "" && req.Offset == nil && req.Coverage == "" {
		// A page outside the enumeration could carry assets from a newer observation.
		return nil, clearMacPhotoScan(ctx, tx)
	}
	id, err := uuid.Parse(req.ScanID)
	if err != nil || id == uuid.Nil || !strings.EqualFold(req.ScanID, id.String()) ||
		req.Offset == nil || *req.Offset < 0 || *req.Offset > math.MaxInt-len(req.Assets) ||
		req.Coverage != "limited" && req.Coverage != "full" ||
		req.Coverage == "limited" && *req.Offset != 0 && len(req.Assets) == 0 {
		return nil, errMacPhotoScan
	}
	if *req.Offset == 0 {
		// Record each accepted generation, including aborted and completed scans, so a
		// replayed first page cannot replace a new in-progress enumeration.
		result, err := tx.ExecContext(ctx, `INSERT INTO most_source_state (account_id, key, value)
			VALUES (?, ?, '1') ON CONFLICT DO NOTHING`, macPhotosAccount, macPhotoAcceptedScan+id.String())
		if err != nil {
			return nil, err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return nil, errMacPhotoScan
		}
	} else {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT value FROM most_source_state WHERE account_id = ? AND key = ?`,
			macPhotosAccount, macPhotoActiveScan).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		var active macPhotoScan
		if err != nil || json.Unmarshal([]byte(raw), &active) != nil ||
			active.ID != id.String() || active.NextOffset != *req.Offset {
			return nil, errMacPhotoScan
		}
	}
	return &macPhotoScan{ID: id.String(), NextOffset: *req.Offset + len(req.Assets)}, nil
}

func clearMacPhotoScan(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM most_source_state WHERE account_id = ? AND key = ?`,
		macPhotosAccount, macPhotoActiveScan)
	return err
}

func finishMacPhotoScan(ctx context.Context, tx *sql.Tx, req macPhotoIngestRequest, scan macPhotoScan) (retired bool, err error) {
	if len(req.Assets) > 0 {
		args := []any{scan.ID, macPhotosAccount, scan.ID}
		for _, asset := range req.Assets {
			args = append(args, macPhotoAssetPrefix+asset.ID)
		}
		// Stamp even observed assets whose content was preserved because the provider
		// supplied an older revision. A repeated asset cannot advance the page offset.
		keys := strings.Repeat("?,", len(req.Assets)-1) + "?"
		result, err := tx.ExecContext(ctx, `UPDATE most_source_state SET value = json_set(value, '$.scan_id', ?)
			WHERE account_id = ? AND json_extract(value, '$.scan_id') IS NOT ? AND key IN (`+keys+`)`, args...)
		if err != nil {
			return false, err
		}
		if n, _ := result.RowsAffected(); n != int64(len(req.Assets)) {
			return false, errMacPhotoScan
		}
	}
	if req.Coverage == "full" {
		result, err := tx.ExecContext(ctx, `DELETE FROM most_source_state WHERE account_id = ?
			AND key >= 'asset/' AND key < 'asset0' AND json_extract(value, '$.scan_id') IS NOT ?`,
			macPhotosAccount, scan.ID)
		if err != nil {
			return false, err
		}
		n, _ := result.RowsAffected()
		return n > 0, clearMacPhotoScan(ctx, tx)
	}
	if scan.NextOffset == 0 {
		return false, clearMacPhotoScan(ctx, tx)
	}
	raw, err := json.Marshal(scan)
	if err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO most_source_state (account_id, key, value) VALUES (?, ?, ?)
		ON CONFLICT (account_id, key) DO UPDATE SET value = excluded.value`, macPhotosAccount, macPhotoActiveScan, string(raw))
	return false, err
}

func (c *Core) listMacPhotos(ctx context.Context, req macPhotoPageRequest) (macPhotoPage, error) {
	page := macPhotoPage{Assets: []macPhotoAsset{}}
	if req.Limit < 0 || req.Limit > macPhotoBatchLimit {
		return page, errors.New("invalid Apple Photos page size")
	}
	if req.Limit == 0 {
		req.Limit = 100
	}
	prefs, err := c.reads.Prefs(ctx, "")
	if err != nil {
		return page, err
	}
	profile := prefs["profile.active"]
	if profile == "" {
		profile = store.GlobalProfile
	}
	if req.ProfileID != "" && req.ProfileID != profile {
		return page, errors.New("the active profile changed")
	}
	allowed, all, err := c.reads.ProfileAccounts(ctx, profile)
	if err != nil || !all && !allowed[macPhotosAccount] {
		return page, err
	}
	cursor := macPhotoCursor{CreationMS: macPhotoDateMax + 1}
	if req.After != "" {
		if len(req.After) > 2048 {
			return page, errors.New("invalid Apple Photos cursor")
		}
		raw, err := base64.RawURLEncoding.DecodeString(req.After)
		if err != nil || json.Unmarshal(raw, &cursor) != nil || !validMacPhotoID(cursor.ID) ||
			cursor.ProfileID != profile || cursor.CreationMS < macPhotoUndated || cursor.CreationMS > macPhotoDateMax {
			return page, errors.New("invalid Apple Photos cursor")
		}
	}
	rows, err := c.reads.DB.QueryContext(ctx, `WITH assets(key, value, captured) AS (
			SELECT key, value, COALESCE(json_extract(value, '$.creation_ms'), ?)
			FROM most_source_state
			WHERE account_id = ? AND key >= 'asset/' AND key < 'asset0'
				AND EXISTS (SELECT 1 FROM most_account WHERE id = ? AND network = ? AND kind = 'photos'
					AND COALESCE(bridge_id, '') = '')
				AND COALESCE(NULLIF((SELECT value FROM most_pref WHERE scope = '' AND key = 'profile.active'), ''), ?) = ?
		)
		SELECT value FROM assets WHERE captured < ? OR (captured = ? AND key > ?)
		ORDER BY captured DESC, key LIMIT ?`,
		macPhotoUndated, macPhotosAccount, macPhotosAccount, macPhotosNetwork, store.GlobalProfile, profile,
		cursor.CreationMS, cursor.CreationMS, macPhotoAssetPrefix+cursor.ID, req.Limit+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	return readMacPhotoPage(rows, profile, req.Limit)
}

func readMacPhotoPage(rows *sql.Rows, profile string, limit int) (macPhotoPage, error) {
	page := macPhotoPage{Assets: []macPhotoAsset{}}
	for rows.Next() {
		if len(page.Assets) == limit {
			last := page.Assets[len(page.Assets)-1]
			cursor := macPhotoCursor{ID: last.ID, CreationMS: macPhotoUndated, ProfileID: profile}
			if last.CreationMS != nil {
				cursor.CreationMS = *last.CreationMS
			}
			raw, err := json.Marshal(cursor)
			if err != nil {
				return macPhotoPage{}, err
			}
			page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		var raw string
		var asset macPhotoAsset
		if err := rows.Scan(&raw); err != nil {
			return macPhotoPage{}, err
		}
		if err := json.Unmarshal([]byte(raw), &asset); err != nil {
			return macPhotoPage{}, err
		}
		page.Assets = append(page.Assets, asset)
	}
	return page, rows.Err()
}
