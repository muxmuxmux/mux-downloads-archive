package api

import (
	"testing"
	"time"
)

func TestParseEmailOperators(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	op := parseEmailOperators(`from:alice@example.com subject:"lunch plans" newer_than:7d is:unread invoice`, now)
	if op.From != "alice@example.com" || op.Subject != "lunch plans" || op.Words != "invoice" ||
		op.SinceTS != now.Add(-7*24*time.Hour).UnixMilli() {
		t.Fatalf("%+v", op)
	}
	op = parseEmailOperators("after:2026/11/01 before:2026-11-15 to:bob in:Receipts", now)
	if op.To != "bob" || op.SinceTS == 0 || op.UntilTS <= op.SinceTS || len(op.Folders) != 1 || op.Words != "" {
		t.Fatalf("%+v", op)
	}
	if op := parseEmailOperators("*", now); op.Words != "*" {
		t.Fatalf("%+v", op) // store.EmailWords drops it, so "*" lists the newest mail
	}
	if op := parseEmailOperators("newer_than:2d", now); op.Words != "" || op.SinceTS != now.Add(-48*time.Hour).UnixMilli() {
		t.Fatalf("%+v", op)
	}
}
