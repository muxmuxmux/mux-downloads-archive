package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"most/core/knowledge"
)

const (
	LinkedInConnectionCollection = "linkedin.archive.connections"
	LinkedInMessageCollection    = "linkedin.archive.messages"
	LinkedInInvitationCollection = "linkedin.archive.invitations"
	linkedInArchiveSchema        = 1
)

func recordLinkedInConnections(ctx context.Context, tx *sql.Tx, owner string, entries []DirectoryEntry, ids []int64) error {
	records := make([]knowledge.Record, 0, len(entries))
	for i, entry := range entries {
		record := knowledge.Record{NativeKey: entry.NativeID, Kind: "identity", IdentityID: &ids[i]}
		addProviderFact(&record, "contact.name", entry.Name)
		addProviderFact(&record, "contact.profile_url", entry.Extra["export_url"])
		addProviderFact(&record, "employment.company", entry.Extra["export_company"])
		addProviderFact(&record, "employment.title", entry.Extra["export_position"])
		addProviderFact(&record, "connection.date", entry.Extra["export_date"])
		addProviderFact(&record, "relationship.kind", entry.Relation)
		for _, key := range entry.Keys {
			if key[0] == "email" {
				addProviderFact(&record, "contact.email", key[1])
			}
		}
		records = append(records, record)
	}
	return applyProviderBatch(ctx, tx, knowledge.Batch{AccountID: owner, Collection: LinkedInConnectionCollection,
		SchemaVersion: linkedInArchiveSchema, Coverage: knowledge.Snapshot, Records: records})
}

func recordLinkedInHistory(ctx context.Context, tx *sql.Tx, owner string, sections map[string][]LinkedInArchiveEntry) error {
	for _, section := range []struct{ kind, collection string }{
		{LinkedInArchiveMessage, LinkedInMessageCollection},
		{LinkedInArchiveInvitation, LinkedInInvitationCollection},
	} {
		rows, present := sections[section.kind]
		if !present {
			continue
		}
		records := make([]knowledge.Record, 0, len(rows))
		for ordinal, entry := range rows {
			// The export lacks stable per-message and per-invitation IDs. These keys address an
			// exact row within the committed section revision and are never used to merge chats.
			record := knowledge.Record{NativeKey: fmt.Sprintf("%016x", ordinal), Kind: section.kind, ArchiveOrdinal: &ordinal}
			if entry.Timestamp != 0 {
				addProviderFact(&record, "history.occurred_at", providerInstant(entry.Timestamp))
			}
			if LinkedInProfileSlug(entry.FromURL) != "" {
				addProviderFact(&record, "history.from_url", entry.FromURL)
			}
			if LinkedInProfileSlug(entry.ToURL) != "" {
				addProviderFact(&record, "history.to_url", entry.ToURL)
			}
			if section.kind == LinkedInArchiveMessage {
				addProviderFact(&record, "message.conversation", entry.Conversation)
			} else {
				addProviderFact(&record, "request.direction", strings.ToLower(entry.Direction))
				addProviderFact(&record, "request.actionability", "historical")
			}
			records = append(records, record)
		}
		if err := applyProviderBatch(ctx, tx, knowledge.Batch{AccountID: owner, Collection: section.collection,
			SchemaVersion: linkedInArchiveSchema, Coverage: knowledge.Snapshot, Records: records}); err != nil {
			return err
		}
	}
	return nil
}

func forgetLinkedInProviderStreams(ctx context.Context, tx *sql.Tx, owner string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM most_provider_stream WHERE account_id=? AND collection IN (?,?,?)`,
		owner, LinkedInConnectionCollection, LinkedInMessageCollection, LinkedInInvitationCollection)
	return err
}
