package muxrules

import (
	"testing"

	"most/core/store"
)

// The store's v54 migration creates exactly this package's tables.
func TestStoreMigrationMatchesSchema(t *testing.T) {
	if store.MuxAIRulesSchema != Schema {
		t.Fatal("store.MuxAIRulesSchema differs from muxrules.Schema; keep the v54 migration and the package in step")
	}
}
