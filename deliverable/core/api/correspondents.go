package api

import (
	"time"
)

// collectCorrespondents records the addresses the user has emailed as email provenance of each
// email account (directory.md "Directory sources": email correspondents are counted locally). It
// runs at most hourly.
func (c *Core) collectCorrespondents() {
	last, _ := c.Store.SourceState(c.ctx, "people", "correspondents/last")
	if last != "" {
		if ts, err := time.Parse(time.RFC3339, last); err == nil && time.Since(ts) < time.Hour {
			return
		}
	}
	if n, err := c.Store.RecordCorrespondents(c.ctx); err != nil {
		c.log.Warn().Err(err).Msg("Failed to record email correspondents")
	} else if n > 0 {
		c.markPeopleDirty()
	}
	_ = c.Store.SetSourceState(c.ctx, "people", "correspondents/last", time.Now().UTC().Format(time.RFC3339))
}
