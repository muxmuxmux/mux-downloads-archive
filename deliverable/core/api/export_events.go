package api

import (
	"regexp"
	"slices"
)

// exportEvent is an Android provider-export diagnostic kept in Core's persistent log. Only fixed
// events, whitelisted field names and enum-shaped values are logged; anything else is dropped.
type exportEvent struct {
	Network string            `json:"network"`
	Event   string            `json:"event"`
	Fields  map[string]string `json:"fields"`
}

var (
	exportEventNetworks = []string{"linkedin", "messenger", "instagram"}
	exportEventNames    = []string{
		"browser_destination_rejected", "file_destination_rejected", "archive_destination",
		"transfer_response", "transfer_body", "transfer_result", "file_selection", "ready_import_stopped",
	}
	exportEventFields = []string{
		"scope", "class", "gesture", "redirect", "origin", "host_class", "delivery", "redirect_count",
		"status", "media_class", "set_cookie_presence", "cookie_count", "request_headers", "prefix_class",
		"title_marker", "refresh_marker", "result", "issue", "stage", "error",
	}
	// Enum-shaped values: class names, status codes and comma-joined header names.
	exportEventValue = regexp.MustCompile(`^[A-Za-z0-9_\-,]{1,160}$`)
)

func (c *Core) logExportEvent(e exportEvent) {
	if !slices.Contains(exportEventNetworks, e.Network) || !slices.Contains(exportEventNames, e.Event) {
		return
	}
	event := c.log.Info().Str("stage", "android_"+e.Event).Str("network", e.Network)
	for _, key := range exportEventFields {
		if value, ok := e.Fields[key]; ok && exportEventValue.MatchString(value) {
			event.Str(key, value)
		}
	}
	event.Msg("Provider archive")
}
