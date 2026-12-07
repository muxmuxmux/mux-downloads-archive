// Package sources holds what the native sources (architecture.md: gmail, github, …) share. Each
// source writes into the store directly and reports its changes through a Sink.
package sources

import (
	"context"

	"most/core/store"
)

// Account health states, the same strings bridgev2 uses so the UI shows one kind of badge
// (login-and-health.md).
const (
	StateConnecting  = "CONNECTING"
	StateConnected   = "CONNECTED"
	StateBackfilling = "BACKFILLING"
	StateTransient   = "TRANSIENT_DISCONNECT"
	StateBadCreds    = "BAD_CREDENTIALS"
	// StateNeedsReauth is a working account whose sign-in lacks permissions a feature needs: it
	// keeps syncing, and signing in again fixes it (github.md "New permissions").
	StateNeedsReauth  = "NEEDS_REAUTH"
	StateUnknownError = "UNKNOWN_ERROR"
)

// Sink receives a source's changes so the core can push them to the UI.
type Sink interface {
	ItemAdded(ctx context.Context, it *store.Item, notify bool)
	ItemChanged(ctx context.Context, conversationID int64, nativeID string)
	ConversationChanged(ctx context.Context, conversationID int64)
	// ConversationRemoved reports a conversation that no longer exists (an emptied email thread).
	ConversationRemoved(ctx context.Context, conversationID int64)
	// AccountState updates an account's health badge.
	AccountState(ctx context.Context, accountID, state, errMsg string)
}

// BlobStore keeps content-addressed blobs (raw MIME, contact photos).
type BlobStore interface {
	Put(data []byte) (string, error)
}
