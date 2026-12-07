//go:build no_linkedin

package api

func (c *Core) verifyLinkedInExportProfile(_, _, _ string) bool { return false }
