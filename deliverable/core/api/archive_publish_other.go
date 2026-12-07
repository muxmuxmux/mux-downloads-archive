//go:build !android

package api

import "os"

func publishVerifiedArchive(staged, destination string) error {
	return os.Link(staged, destination)
}
