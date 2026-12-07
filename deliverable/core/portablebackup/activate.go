package portablebackup

import (
	"context"
	"database/sql"
	"net/url"

	"errors"
	"fmt"
	"most/core/store"
	"os"
	"path/filepath"
	"strings"
)

const liveName = "most"
const generationMarker = ".most-restore-generation"

// preparedRestore identifies a private, verified generation by its stage
// directory name. The host must hold its startup/worker maintenance gate for
// activation and rollback, and persist this identifier before activation.
type preparedRestore struct {
	parent string
	id     string
}

func preparePhotoRestore(ctx context.Context, parent, stage string, m manifest) (preparedRestore, error) {
	id := filepath.Base(stage)
	if filepath.Clean(stage) != filepath.Join(parent, id) || !validStageID(id) {
		return preparedRestore{}, errInvalid
	}
	info, err := os.Lstat(stage)
	if err != nil || !info.IsDir() {
		return preparedRestore{}, errInvalid
	}
	if err := validatePhotoStage(ctx, stage, m); err != nil {
		return preparedRestore{}, err
	}
	if m.Schema < store.CurrentSchemaVersion() {
		if err := migratePreparedDB(ctx, filepath.Join(stage, "most.db")); err != nil {
			return preparedRestore{}, err
		}
		// The authenticated manifest describes the original document. Validate
		// the derived database against the current schema and the same scope.
		current := m
		current.Schema = store.CurrentSchemaVersion()
		if err := validatePhotoStage(ctx, stage, current); err != nil {
			return preparedRestore{}, err
		}
	}
	generation := preparedRestore{parent: parent, id: id}
	file, err := os.OpenFile(filepath.Join(stage, generationMarker), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return preparedRestore{}, err
	}
	defer file.Close()
	if _, err = file.WriteString(id); err != nil {
		return preparedRestore{}, err
	}
	if err = file.Sync(); err != nil {
		return preparedRestore{}, err
	}
	if err = file.Close(); err != nil {
		return preparedRestore{}, err
	}
	// The extracted payloads were synced as they were written. Sync the
	// directories containing their entries before moving the generation.
	for _, dir := range stageDirectories(stage, m) {
		if err := syncDir(dir); err != nil {
			return preparedRestore{}, err
		}
	}
	if err = syncDir(parent); err != nil {
		return preparedRestore{}, err
	}
	return generation, nil
}

func validStageID(id string) bool {
	numeric, ok := strings.CutPrefix(id, ".most-restore-")
	if !ok || numeric == "" || len(numeric) > 20 {
		return false
	}
	for _, digit := range numeric {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func stageDirectories(stage string, m manifest) []string {
	var dirs []string
	seen := make(map[string]bool)
	for _, file := range m.Files {
		if !strings.HasPrefix(file.Name, "blobs/") {
			continue
		}
		dir := filepath.Join(stage, filepath.Dir(file.Name))
		if !seen[dir] {
			dirs = append(dirs, dir)
			seen[dir] = true
		}
	}
	if len(dirs) != 0 {
		dirs = append(dirs, filepath.Join(stage, "blobs"))
	}
	return append(dirs, stage)
}

// setActive atomically exchanges the generation and the existing data root.
// A repeat after an interrupted restart is a no-op if the generation is already
// in the requested position. The displaced directory is kept for rollback.
// A sync error can occur after a successful exchange. The caller must inspect
// the generation position before restarting or attempting a rollback.
func (r preparedRestore) setActive(want bool) error {
	if !validStageID(r.id) {
		return errInvalid
	}
	parent, err := os.Open(r.parent)
	if err != nil {
		return err
	}
	defer parent.Close()
	live, stage := filepath.Join(r.parent, liveName), filepath.Join(r.parent, r.id)
	for _, path := range []string{live, stage} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			return errInvalid
		}
	}
	active, err := hasGeneration(live, r.id)
	if err != nil {
		return err
	}
	pending, err := hasGeneration(stage, r.id)
	if err != nil {
		return err
	}
	if active == pending {
		return errInvalid
	}
	if active != want {
		if err := exchangeDirectories(int(parent.Fd()), liveName, r.id); err != nil {
			return fmt.Errorf("atomic restore exchange unavailable: %w", err)
		}
	}
	return parent.Sync()
}

func hasGeneration(dir, id string) (bool, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	info, err := root.Lstat(generationMarker)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64 {
		return false, errInvalid
	}
	value, err := root.ReadFile(generationMarker)
	return string(value) == id, err
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// ActivateFreshPhotoDocument installs a verified stage only when there is no
// existing store. The host calls this before starting Core under its startup gate.
func ActivateFreshPhotoDocument(parent, token string) error {
	if !validStageID(token) {
		return errInvalid
	}
	stage := filepath.Join(parent, token)
	info, err := os.Lstat(stage)
	if errors.Is(err, os.ErrNotExist) {
		marked, checkErr := hasGeneration(filepath.Join(parent, liveName), token)
		if checkErr != nil || !marked {
			return errInvalid
		}
		return syncDir(parent)
	}
	if err != nil || !info.IsDir() {
		return errInvalid
	}
	prepared, err := hasGeneration(stage, token)
	if err != nil || !prepared {
		return errInvalid
	}
	dir, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := installFreshDirectory(int(dir.Fd()), token, liveName); err != nil {
		return err
	}
	return dir.Sync()
}

// DiscardPhotoDocument removes only a private stage created by this format.
func DiscardPhotoDocument(parent, token string) error {
	if !validStageID(token) {
		return errInvalid
	}
	stage := filepath.Join(parent, token)
	info, err := os.Lstat(stage)
	if err != nil || !info.IsDir() {
		return errInvalid
	}
	marked, err := hasGeneration(stage, token)
	if err != nil || !marked {
		return errInvalid
	}
	return os.RemoveAll(stage)
}

func migratePreparedDB(ctx context.Context, filename string) error {
	db, err := sql.Open("sqlite3", sqliteURI(filename, url.Values{"_journal_mode": {"delete"}}))
	if err != nil {
		return err
	}
	defer db.Close()
	if err = store.New(db).Upgrade(ctx); err != nil {
		return err
	}
	if err = db.Close(); err != nil {
		return err
	}
	file, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}
