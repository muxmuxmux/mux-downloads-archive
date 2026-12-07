package api

import (
	"context"
	"strings"

	"most/core/localmx"
	"most/core/logos"
)

const logoReframeVersion = "logos.frame.transparent.v1"

// reframeCachedLogos corrects only local images that would be clipped and leaves lookup dates
// alone. The regular worker and an open picker can continue replacing rows independently.
func (c *Core) reframeCachedLogos(ctx context.Context) bool {
	if c.blobs == nil {
		return false
	}
	if done, err := c.Store.Meta(ctx, logoReframeVersion); err != nil || done == "1" {
		return false
	}
	cached, err := c.Store.SenderLogos(ctx)
	if err != nil {
		return false
	}
	corrected := make(map[string]string)
	changed := false
	for _, byDomain := range cached {
		for _, row := range byDomain {
			if ctx.Err() != nil {
				return changed
			}
			if !row.Usable() {
				continue
			}
			if _, seen := corrected[row.Blob]; !seen {
				corrected[row.Blob] = ""
				hash, ok := strings.CutPrefix(row.Blob, "mxc://"+localmx.ServerName+"/")
				if !ok {
					continue
				}
				raw, err := c.blobs.ReadBounded(ctx, hash, 512<<10)
				if err != nil {
					continue
				}
				picture, err := logos.ReframeCachedLogoPNG(raw)
				if err != nil {
					c.log.Warn().Err(err).Msg("Failed to reframe a cached logo")
					return changed
				}
				if len(picture) == 0 {
					continue
				}
				hash, err = c.blobs.Put(picture)
				if err != nil {
					c.log.Warn().Err(err).Msg("Failed to keep a reframed logo")
					return changed
				}
				corrected[row.Blob] = string(c.blobs.URI(hash))
			}
			if blob := corrected[row.Blob]; blob != "" {
				ok, err := c.Store.ReplaceSenderLogoBlob(ctx, row, blob)
				if err != nil {
					c.log.Warn().Err(err).Msg("Failed to update a cached logo frame")
					return changed
				}
				changed = changed || ok
			}
		}
	}
	_ = c.Store.SetMeta(ctx, logoReframeVersion, "1")
	return changed
}
