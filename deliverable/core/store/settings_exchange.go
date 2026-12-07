package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
)

const (
	settingsExchangeKey     = "settings_exchange.v1"
	settingsExchangeVersion = 1
	maxSettingsExchangeSize = 16 << 10
	maxSettingsRevision     = (1 << 53) - 1
)

var errInvalidSettingsExchange = errors.New("invalid Mux settings file")

// SettingsExchangeFile is the complete, portable settings record for the host to publish.
type SettingsExchangeFile struct {
	FileName string `json:"file_name"`
	Contents string `json:"contents"`
}

type settingsExchangePreference struct {
	defaultValue string
	validValues  []string
}

// Every key is device-global presentation state whose values are closed enumerations.
// In particular, preferences containing saved account or profile keys stay out of this map.
var exchangePreferences = map[string]settingsExchangePreference{
	"appearance.network_icons": {"colour", []string{"colour", "mono"}},
	"calendar.view":            {"schedule", []string{"schedule", "day", "three_days", "week", "month"}},
	"graph.me":                 {"0", []string{"0", "1"}},
	"hub.rail_labels":          {"0", []string{"0", "1"}},
}

func (p settingsExchangePreference) valid(value string) bool {
	for _, allowed := range p.validValues {
		if allowed == value {
			return true
		}
	}
	return false
}

type settingsExchangeEdit struct {
	Revision uint64 `json:"revision"`
	Value    string `json:"value"`
}

type settingsExchangeStamp struct {
	Origin string `json:"origin"`
	settingsExchangeEdit
}

type settingsExchangeState struct {
	Origin   string                           `json:"origin"`
	Revision uint64                           `json:"revision"`
	Latest   map[string]settingsExchangeStamp `json:"latest"`
}

type settingsExchangeRecord struct {
	Version int                             `json:"version"`
	Origin  string                          `json:"origin"`
	Edits   map[string]settingsExchangeEdit `json:"edits"`
}

type SettingsExchangeImport struct {
	Status  string            `json:"status"`
	Changed int               `json:"changed"`
	Values  map[string]string `json:"-"`
}

func settingsFileName(data []byte) string {
	sum := sha256.Sum256(data)
	return "mux-settings-v1-" + hex.EncodeToString(sum[:]) + ".json"
}

func parseSettingsExchange(file SettingsExchangeFile) (settingsExchangeRecord, error) {
	var record settingsExchangeRecord
	raw := []byte(file.Contents)
	if len(raw) == 0 || len(raw) > maxSettingsExchangeSize || file.FileName != settingsFileName(raw) {
		return record, errInvalidSettingsExchange
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return record, errInvalidSettingsExchange
	}
	origin, err := hex.DecodeString(record.Origin)
	if err != nil || len(origin) != 16 || record.Origin != hex.EncodeToString(origin) ||
		record.Version != settingsExchangeVersion || len(record.Edits) == 0 || len(record.Edits) > len(exchangePreferences) {
		return record, errInvalidSettingsExchange
	}
	for key, edit := range record.Edits {
		pref, ok := exchangePreferences[key]
		if !ok || !pref.valid(edit.Value) || edit.Revision == 0 || edit.Revision > maxSettingsRevision {
			return record, errInvalidSettingsExchange
		}
	}
	// The publisher always emits canonical JSON. Reject unknown or repeated members as well as
	// extra payload even when a document's supplied bytes match its filename.
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(raw, canonical) {
		return record, errInvalidSettingsExchange
	}
	return record, nil
}

func readSettingsExchangeState(ctx context.Context, tx *sql.Tx) (settingsExchangeState, error) {
	var state settingsExchangeState
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM most_meta WHERE key = ?`, settingsExchangeKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		origin := make([]byte, 16)
		if _, err = rand.Read(origin); err != nil {
			return state, err
		}
		return settingsExchangeState{Origin: hex.EncodeToString(origin), Latest: make(map[string]settingsExchangeStamp)}, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal([]byte(raw), &state)
	return state, err
}

func saveSettingsExchangeState(ctx context.Context, tx *sql.Tx, state settingsExchangeState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return setMeta(ctx, tx, settingsExchangeKey, string(raw))
}

func readExchangePreferences(ctx context.Context, tx *sql.Tx) (map[string]string, error) {
	values := make(map[string]string, len(exchangePreferences))
	for key, pref := range exchangePreferences {
		var value string
		err := tx.QueryRowContext(ctx, `SELECT value FROM most_pref WHERE scope = '' AND key = ?`, key).Scan(&value)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if !pref.valid(value) {
			value = pref.defaultValue
		}
		values[key] = value
	}
	return values, nil
}

// stageLocalSettings detects edits compared with the last known local or incoming value.
// A fresh device has no opinion on an unchanged default.
func (s *settingsExchangeState) stageLocalSettings(values map[string]string) error {
	for _, key := range slices.Sorted(maps.Keys(exchangePreferences)) {
		pref := exchangePreferences[key]
		value := values[key]
		prior, known := s.Latest[key]
		if (!known && value == pref.defaultValue) || (known && value == prior.Value) {
			continue
		}
		if s.Revision >= maxSettingsRevision {
			return errors.New("Mux settings revision limit reached")
		}
		s.Revision++
		s.Latest[key] = settingsExchangeStamp{
			Origin:               s.Origin,
			settingsExchangeEdit: settingsExchangeEdit{Revision: s.Revision, Value: value},
		}
	}
	return nil
}

func (s *Store) ExportSettingsExchange(ctx context.Context) (SettingsExchangeFile, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return SettingsExchangeFile{}, err
	}
	defer func() { _ = tx.Rollback() }()
	state, err := readSettingsExchangeState(ctx, tx)
	if err != nil {
		return SettingsExchangeFile{}, err
	}
	values, err := readExchangePreferences(ctx, tx)
	if err != nil {
		return SettingsExchangeFile{}, err
	}
	if err = state.stageLocalSettings(values); err != nil {
		return SettingsExchangeFile{}, err
	}
	record := settingsExchangeRecord{
		Version: settingsExchangeVersion, Origin: state.Origin, Edits: make(map[string]settingsExchangeEdit),
	}
	for key, stamp := range state.Latest {
		if stamp.Origin == state.Origin {
			record.Edits[key] = stamp.settingsExchangeEdit
		}
	}
	out := SettingsExchangeFile{}
	if len(record.Edits) != 0 {
		data, err := json.Marshal(record)
		if err != nil {
			return out, err
		}
		out = SettingsExchangeFile{FileName: settingsFileName(data), Contents: string(data)}
	}
	if err = saveSettingsExchangeState(ctx, tx, state); err != nil {
		return SettingsExchangeFile{}, err
	}
	return out, tx.Commit()
}

func (s *Store) ImportSettingsExchange(ctx context.Context, file SettingsExchangeFile) (SettingsExchangeImport, error) {
	result := SettingsExchangeImport{Status: "unchanged"}
	record, err := parseSettingsExchange(file)
	if err != nil {
		return result, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	state, err := readSettingsExchangeState(ctx, tx)
	if err != nil {
		return result, err
	}
	if state.Origin == record.Origin {
		result.Status = "own_device"
		return result, nil
	}
	values, err := readExchangePreferences(ctx, tx)
	if err != nil {
		return result, err
	}
	before := maps.Clone(state.Latest)
	if err = state.stageLocalSettings(values); err != nil {
		return result, err
	}
	result.Values = make(map[string]string)
	for key, edit := range record.Edits {
		prior := state.Latest[key]
		if edit.Revision < prior.Revision || (edit.Revision == prior.Revision && record.Origin <= prior.Origin) {
			continue
		}
		state.Revision = max(state.Revision, edit.Revision)
		state.Latest[key] = settingsExchangeStamp{Origin: record.Origin, settingsExchangeEdit: edit}
		if values[key] == edit.Value {
			continue
		}
		if err = setPref(ctx, tx, "", key, edit.Value); err != nil {
			return result, err
		}
		result.Values[key] = edit.Value
	}
	if !maps.Equal(before, state.Latest) {
		if err = saveSettingsExchangeState(ctx, tx, state); err != nil {
			return result, err
		}
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	result.Changed = len(result.Values)
	if result.Changed != 0 {
		result.Status = "applied"
	}
	return result, nil
}
