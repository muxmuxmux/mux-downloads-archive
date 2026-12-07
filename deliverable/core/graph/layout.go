package graph

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
)

const layoutPreference = "layout/settled/v1"
const layoutEntries = 4
const layoutMaxBytes = (4096 + 1) * 8 // two float32 coordinates per person and an optional motion header

type layoutSnapshot struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func validLayoutKey(key string) bool {
	if len(key) != 64 {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil
}

func validLayoutValue(value string) bool {
	if len(value) > base64.StdEncoding.EncodedLen(layoutMaxBytes) {
		return false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(value)
	return err == nil && len(data) > 0 && len(data) <= layoutMaxBytes && len(data)%8 == 0
}

func layoutSnapshots(raw string) []layoutSnapshot {
	if len(raw) > layoutEntries*(base64.StdEncoding.EncodedLen(layoutMaxBytes)+128) {
		return nil
	}
	var snapshots []layoutSnapshot
	if json.Unmarshal([]byte(raw), &snapshots) != nil || len(snapshots) > layoutEntries {
		return nil
	}
	return snapshots
}

// Layout reads the coordinate snapshot for a client-validated layout fingerprint.
func (g *Graph) Layout(ctx context.Context, key string) (string, error) {
	if !validLayoutKey(key) {
		return "", errors.New("invalid graph layout key")
	}
	db, err := g.conn(true)
	if errors.Is(err, ErrOff) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	raw, err := metaGet(ctx, db, layoutPreference)
	if err != nil {
		return "", err
	}
	for _, snapshot := range layoutSnapshots(raw) {
		if snapshot.Key == key && validLayoutValue(snapshot.Value) {
			return snapshot.Value, nil
		}
	}
	return "", nil
}

// SaveLayout keeps the most recently saved layouts in the existing Graph preference store.
func (g *Graph) SaveLayout(ctx context.Context, key, value string) error {
	if !validLayoutKey(key) || !validLayoutValue(value) {
		return errors.New("invalid graph layout snapshot")
	}
	db, err := g.conn(true)
	if errors.Is(err, ErrOff) {
		return nil
	}
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	raw, err := metaGetTx(ctx, tx, layoutPreference)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	prior := layoutSnapshots(raw)
	for _, snapshot := range prior {
		if snapshot.Key == key && snapshot.Value == value {
			return nil
		}
	}
	snapshots := []layoutSnapshot{{key, value}}
	for _, snapshot := range prior {
		if len(snapshots) == layoutEntries {
			break
		}
		if snapshot.Key != key && validLayoutKey(snapshot.Key) && validLayoutValue(snapshot.Value) {
			snapshots = append(snapshots, snapshot)
		}
	}
	encoded, err := json.Marshal(snapshots)
	if err != nil {
		return err
	}
	if err = metaSetTx(ctx, tx, layoutPreference, string(encoded)); err != nil {
		return err
	}
	return tx.Commit()
}
