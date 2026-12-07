package portablebackup

import (
	"context"
	"io"
	"os"
)

// PhotoDocumentStats describes the scope available for an offline restore
// confirmation. FileBytes is the total decoded size of the staged files.
type PhotoDocumentStats struct {
	Scope     string `json:"scope"`
	FileCount int    `json:"file_count"`
	FileBytes int64  `json:"file_bytes"`
}

// GenerateRecoveryCode returns the secret to keep separately from the document.
func GenerateRecoveryCode() (string, error) { return recoveryCode() }

// WritePhotoDocument builds the private projection and writes only encrypted
// bytes to dst. The host owns the document handle and verifies it after close.
// It must prevent lifecycle operations which move or replace the source store
// while the snapshot is being prepared.
func WritePhotoDocument(ctx context.Context, dst io.Writer, sourceDB, sourceBlobs, stagingParent, code string) (PhotoDocumentStats, error) {
	if _, err := canonicalCode(code); err != nil {
		return PhotoDocumentStats{}, err
	}
	dir, m, err := stagePhotoSnapshot(ctx, sourceDB, sourceBlobs, stagingParent)
	if err != nil {
		return PhotoDocumentStats{}, err
	}
	defer os.RemoveAll(dir)
	if err = validatePhotoStage(ctx, dir, m); err != nil {
		return PhotoDocumentStats{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return PhotoDocumentStats{}, err
	}
	defer root.Close()
	if err = writeArchive(ctx, dst, root, m, code); err != nil {
		return PhotoDocumentStats{}, err
	}
	return PhotoDocumentStats{Scope: m.Scope, FileCount: len(m.Files), FileBytes: m.Bytes}, nil
}

// StagePhotoDocument verifies the encrypted document and prepares a generation
// for a restore preview. It has no effects on the live directory. The returned
// token identifies private staged data to the future startup coordinator.
func StagePhotoDocument(ctx context.Context, src io.Reader, parent, code string, availableBytes int64) (string, PhotoDocumentStats, error) {
	stage, m, err := stageArchive(ctx, src, parent, code, availableBytes, photoScope)
	if err != nil {
		return "", PhotoDocumentStats{}, err
	}
	restore, err := preparePhotoRestore(ctx, parent, stage, m)
	if err != nil {
		_ = os.RemoveAll(stage)
		return "", PhotoDocumentStats{}, err
	}
	return restore.id, PhotoDocumentStats{Scope: m.Scope, FileCount: len(m.Files), FileBytes: m.Bytes}, nil
}
