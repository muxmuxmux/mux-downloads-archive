package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"

	"most/core/portablebackup"
	"most/core/store"
)

// CurrentArchiveProfile binds preview and apply to the running Mac's selected profile.
func (c *Core) CurrentArchiveProfile(ctx context.Context, expected string) (string, *store.Profile, error) {
	if !c.cfg.MacHost {
		return "", nil, store.ErrCurrentArchive
	}
	return c.archiveTransferProfile(ctx, expected)
}

func (c *Core) archiveTransferProfile(ctx context.Context, expected string) (string, *store.Profile, error) {
	prefs, err := c.reads.Prefs(ctx, "")
	if err != nil {
		return "", nil, err
	}
	active := prefs["profile.active"]
	if active == "" {
		active = store.GlobalProfile
	}
	if expected != "" && expected != active {
		return "", nil, store.ErrCurrentArchiveProfile
	}
	destination := active
	if active == store.EverythingProfile {
		destination = store.GlobalProfile
	}
	profile, err := c.reads.GetProfile(ctx, destination)
	if err == nil && profile == nil {
		err = store.ErrCurrentArchiveProfile
	}
	return active, profile, err
}

// ApplyCurrentArchive runs only after the native host has proven the staged selection.
// Its streams must be repeatable because the attachment pass precedes the Store transaction.
func (c *Core) ApplyCurrentArchive(ctx context.Context, profileID string, archive store.CurrentArchiveImport) (store.CurrentArchiveReceipt, error) {
	if !c.cfg.MacHost || !store.ValidCurrentArchiveHash(archive.ID) {
		return store.CurrentArchiveReceipt{}, store.ErrCurrentArchive
	}
	return c.applyArchive(ctx, profileID, archive)
}

func (c *Core) applyArchive(ctx context.Context, profileID string, archive store.CurrentArchiveImport) (store.CurrentArchiveReceipt, error) {
	if err := c.publishCurrentArchiveBlobs(ctx, archive); err != nil {
		return store.CurrentArchiveReceipt{}, err
	}
	for _, carried := range archive.Carried {
		if err := c.publishCurrentArchiveBlobs(ctx, carried); err != nil {
			return store.CurrentArchiveReceipt{}, err
		}
	}
	receipt, err := c.Store.ApplyCurrentArchive(ctx, profileID, archive)
	if err == nil && receipt.ContactDecisionsAdded+receipt.ContactsAdded+receipt.IdentitiesAdded+receipt.ConversationsAdded+receipt.ItemsAdded+receipt.GraphRowsAdded+receipt.AccountsAdded+receipt.MembersAdded+receipt.ParticipantsAdded > 0 {
		c.publish(map[string]any{"type": "archive.current.changed", "profile_id": receipt.ProfileID})
	}
	if err == nil && receipt.GraphRowsAdded > 0 {
		if c.graph != nil {
			c.graph.MainChanged()
		}
		c.publish(map[string]any{"type": "graph.changed"})
	}
	return receipt, err
}

func (c *Core) publishCurrentArchiveBlobs(ctx context.Context, archive store.CurrentArchiveImport) error {
	if archive.Items == nil {
		return nil
	}
	seen := map[string]bool{}
	for item, err := range archive.Items {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		hash := item.Attachment
		if hash == "" || seen[hash] {
			continue
		}
		if !store.ValidCurrentArchiveHash(hash) || archive.OpenBlob == nil || c.blobs == nil {
			return store.ErrCurrentArchive
		}
		if _, err = c.blobs.PathFor(c.blobs.URI(hash)); err != nil {
			if err = c.publishCurrentArchiveBlob(ctx, archive, hash); err != nil {
				return err
			}
		}
		seen[hash] = true
	}
	return nil
}

func (c *Core) publishCurrentArchiveBlob(ctx context.Context, archive store.CurrentArchiveImport, want string) error {
	input, err := archive.OpenBlob(want)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := c.blobs.TempFile()
	if err != nil {
		return err
	}
	defer os.Remove(output.Name())
	defer output.Close()
	digest := sha256.New()
	const maxBlob = portablebackup.MaxPortableEntryBytes
	written, err := io.Copy(io.MultiWriter(output, digest), io.LimitReader(archiveBlobReader{ctx: ctx, input: input}, maxBlob+1))
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if written > maxBlob {
		return portablebackup.ErrUnifiedTooLarge
	}
	if hex.EncodeToString(digest.Sum(nil)) != want {
		return portablebackup.ErrArchiveIntegrity
	}
	if err = output.Sync(); err != nil {
		return err
	}
	if err = output.Close(); err != nil {
		return err
	}
	_, err = c.blobs.PutFile(output.Name())
	return err
}

func (c *Core) currentArchiveRead(method string, raw json.RawMessage) (any, error) {
	p, err := parse[struct {
		ProfileID             string `json:"profile_id"`
		After                 int64  `json:"after"`
		Limit                 int    `json:"limit"`
		Query                 string `json:"query"`
		ConversationID        int64  `json:"conversation_id"`
		ArchiveConversationID int64  `json:"archive_conversation_id"`
		ArchiveContactID      int64  `json:"archive_contact_id"`
		GraphEntityID         int64  `json:"graph_entity_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if !c.cfg.MacHost || len(p.Query) > 256 || p.After < 0 || p.ConversationID < 0 ||
		p.ArchiveConversationID < 0 || p.GraphEntityID < 0 || p.ArchiveContactID < 0 {
		return nil, store.ErrCurrentArchive
	}
	ctx := c.ctx
	if p.ProfileID == "" {
		p.ProfileID = store.GlobalProfile
	}
	if p.ConversationID != 0 {
		members, err := c.reads.LoadMembership(ctx)
		if err != nil {
			return nil, err
		}
		conversation, err := c.reads.ConversationLite(ctx, p.ConversationID)
		if err != nil {
			return nil, err
		}
		if conversation == nil || !members.In(conversation, p.ProfileID) {
			return nil, errors.New("conversation is not visible in this profile")
		}
	}
	switch method {
	case "archive.current.contacts":
		return c.reads.CurrentArchiveContacts(ctx, p.ProfileID, p.After, p.Limit, p.Query, p.ArchiveContactID)
	case "archive.current.members":
		return c.reads.CurrentArchiveMembers(ctx, p.ProfileID, p.ArchiveConversationID, p.After, p.Limit)
	case "archive.current.conversations":
		return c.reads.CurrentArchiveConversations(ctx, p.ProfileID, p.ConversationID, p.After, p.Limit, p.Query)
	case "archive.current.items":
		return c.reads.CurrentArchiveItems(ctx, p.ProfileID, p.ArchiveConversationID, p.ConversationID, p.After, p.Limit)
	case "archive.current.graph", "archive.current.graph.facts":
		if _, _, err := c.CurrentArchiveProfile(ctx, p.ProfileID); err != nil {
			return nil, err
		}
		if method == "archive.current.graph.facts" {
			return c.reads.CurrentArchiveGraphFacts(ctx, p.ProfileID, p.GraphEntityID, p.After, p.Limit)
		}
		return c.reads.CurrentArchiveGraph(ctx, p.ProfileID, p.After, p.Limit, p.Query)
	default:
		return nil, store.ErrCurrentArchive
	}
}

func (c *Core) archiveReadProfile(ctx context.Context, requested string) string {
	if requested != "" {
		return requested
	}
	active, _, err := c.archiveTransferProfile(ctx, "")
	if err != nil {
		return store.GlobalProfile
	}
	return active
}

func (c *Core) archiveProfileAllows(ctx context.Context, requested, owner string) bool {
	profile := c.archiveReadProfile(ctx, requested)
	return profile == store.EverythingProfile || profile == owner
}

type archiveBlobReader struct {
	ctx   context.Context
	input io.Reader
}

func (r archiveBlobReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.input.Read(p)
}
