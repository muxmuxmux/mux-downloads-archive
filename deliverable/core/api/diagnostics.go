package api

import (
	"encoding/json"
	"time"

	"most/core/diagnostics"
)

// DiagnosticsSummary is the health summary of diagnostics.snapshot (diagnostics.md "Settings →
// Developer → Diagnostics"): the recorder's counters with the wake-ups from the wake history.
type DiagnosticsSummary struct {
	diagnostics.Summary
	WakesLastHour int   `json:"wakes_last_hour"`
	WakesLastDay  int   `json:"wakes_last_day"`
	WakesSinceTS  int64 `json:"wakes_since_ts"`
}

// handleDiagnostics answers diagnostics.snapshot, diagnostics.record and diagnostics.clear.
func (c *Core) handleDiagnostics(method string, params json.RawMessage) (any, bool, error) {
	switch method {
	case "diagnostics.snapshot":
		p, err := parse[struct {
			Limit int `json:"limit"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"summary": c.diagnosticsSummary(), "issues": c.diag.Issues(p.Limit)}, true, nil
	case "diagnostics.record":
		is, err := parse[diagnostics.Issue](params)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{}, true, c.diag.Record(is)
	case "diagnostics.clear":
		return map[string]any{}, true, c.diag.Clear()
	case "diagnostics.export_event":
		p, err := parse[exportEvent](params)
		if err != nil {
			return nil, true, err
		}
		c.logExportEvent(p)
		return map[string]any{}, true, nil
	}
	return nil, false, nil
}

func (c *Core) diagnosticsSummary() DiagnosticsSummary {
	s := DiagnosticsSummary{Summary: c.diag.Summary()}
	h := c.wakeHistory()
	s.WakesSinceTS = h.Since().UnixMilli()
	now := c.now()
	for _, w := range h.List() {
		age := now.Sub(time.UnixMilli(w.TS))
		if age <= 24*time.Hour {
			s.WakesLastDay++
		}
		if age <= time.Hour {
			s.WakesLastHour++
		}
	}
	return s
}
