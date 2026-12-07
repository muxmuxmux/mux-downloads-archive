package feedback

import (
	"archive/zip"
	"bytes"
	"time"
)

// Folder is the folder every report file sits under inside the ZIP, as in the app.
const Folder = "mux-feedback/"

// Zip packs files under Folder. The same files and time always give the same bytes.
func Zip(files []File, modified time.Time) ([]byte, error) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range files {
		h := &zip.FileHeader{Name: Folder + f.Name, Method: zip.Deflate, Modified: modified.UTC()}
		part, err := w.CreateHeader(h)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(f.Content()); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
