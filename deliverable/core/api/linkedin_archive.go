package api

import (
	"context"
	"errors"
	"io"
	"strings"

	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/sources/fileimport"
	"most/core/store"
)

func (c *Core) importLinkedInArchive(owner string, file io.ReadSeeker, archiveKey string, keepWaiting bool) (store.FileImportStatus, error) {
	archive, err := fileimport.ReadLinkedInArchive(file)
	if err != nil {
		stage, section, class := fileimport.Classify(err)
		c.log.Info().Str("stage", "linkedin_parse_result").Str("parse_stage", stage).Str("section", section).
			Str("error_class", class).Msg("Provider archive")
		// A classified failure has a fixed message without field contents.
		var failure *fileimport.Failure
		if errors.As(err, &failure) {
			return store.FileImportStatus{}, err
		}
		return store.FileImportStatus{}, errors.New("Couldn't read this export. Pick the LinkedIn ZIP or Connections.csv")
	}
	if archive.SkippedRows > 0 || len(archive.SkippedSections) > 0 {
		c.log.Info().Str("stage", "linkedin_parse_ready").Int("skipped_rows", archive.SkippedRows).
			Strs("skipped_sections", archive.SkippedSections).Msg("Provider archive")
	}
	entries, err := fileimport.DirectoryEntries(fileimport.LinkedIn, owner, archive.Connections)
	if err != nil {
		return store.FileImportStatus{}, err
	}
	var matches map[string]int64
	if messages, ok := archive.History[store.LinkedInArchiveMessage]; ok {
		matches, err = c.matchLinkedInArchive(c.ctx, owner, messages)
		if err != nil {
			return store.FileImportStatus{}, err
		}
	}
	status, changed, err := c.Store.ReplaceLinkedInArchive(c.ctx, owner, entries, archive.History, matches,
		store.LinkedInArchiveReceipt{ArchiveKey: archiveKey, ContentHash: archive.ContentHash, KeepWaiting: keepWaiting,
			SkippedRows: archive.SkippedRows, SkippedSections: strings.Join(archive.SkippedSections, ",")})
	if err == nil && changed {
		c.fileImportChanged(owner)
	}
	if err == nil {
		// The standard last step of an import (data-exports.md "Matching after an import").
		if match, merr := c.matchImport(owner); merr == nil {
			status.Match = &match
		}
	}
	return status, err
}

type linkedInArchivePair struct{ owner, peer string }

type linkedInArchiveConversation struct {
	rowID, peerID int64
	room          string
}

// matchLinkedInArchive maps public profile URLs to live Bridge IDs without calling LinkedIn.
func (c *Core) matchLinkedInArchive(ctx context.Context, owner string, messages []store.LinkedInArchiveEntry) (map[string]int64, error) {
	archive := make(map[string][]store.LinkedInArchiveEntry)
	for _, row := range messages {
		if row.Conversation != "" {
			archive[row.Conversation] = append(archive[row.Conversation], row)
		}
	}
	if len(archive) == 0 {
		return nil, nil
	}
	account, err := c.Store.GetAccount(ctx, owner)
	if err != nil || account == nil || account.LoginID == "" {
		return nil, err
	}
	rows, err := c.Store.DB.QueryContext(ctx, `
		SELECT c.id,c.native_id,MIN(i.id)
		FROM most_conversation c
		JOIN most_conversation_identity ci ON ci.conversation_id=c.id
		JOIN most_identity i ON i.id=ci.identity_id
		WHERE c.account_id=? AND c.kind='dm' AND i.network='linkedin' AND i.native_id<>?
		GROUP BY c.id HAVING COUNT(*)=1`, owner, account.LoginID)
	if err != nil {
		return nil, err
	}
	convs := make(map[string][]linkedInArchiveConversation)
	for rows.Next() {
		var conv linkedInArchiveConversation
		if err = rows.Scan(&conv.rowID, &conv.room, &conv.peerID); err != nil {
			rows.Close()
			return nil, err
		}
		bridge, portal, ok := localmx.ParseRoomID(id.RoomID(conv.room))
		if !ok || bridge != "linkedin" || string(portal.Receiver) != account.LoginID {
			continue
		}
		ref := linkedInConv.FindStringSubmatch(string(portal.ID))
		if len(ref) == 2 && len(archive[ref[1]]) > 0 {
			convs[ref[1]] = append(convs[ref[1]], conv)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	matches := map[string]int64{}
	slugs := map[int64]string{}
	conflicted := map[int64]bool{}
	accountSlug := ""
	for conversation, candidates := range convs {
		if len(candidates) != 1 {
			continue
		}
		conv := candidates[0]
		messages := archive[conversation]
		times, err := c.linkedInMessageDirections(ctx, conv)
		if err != nil {
			return nil, err
		}
		pair := linkedInArchiveParticipants(messages, times)
		if pair.peer == "" {
			continue
		}
		if accountSlug != "" && accountSlug != pair.owner {
			return nil, nil // The archive supplies inconsistent evidence about the account.
		}
		accountSlug = pair.owner
		if other := matches[pair.peer]; other != 0 && other != conv.peerID {
			conflicted[other], conflicted[conv.peerID] = true, true
		}
		if other := slugs[conv.peerID]; other != "" && other != pair.peer {
			conflicted[conv.peerID] = true
		}
		matches[pair.peer], slugs[conv.peerID] = conv.peerID, pair.peer
	}
	for slug, peer := range matches {
		if conflicted[peer] {
			delete(matches, slug)
		}
	}
	return matches, nil
}

func (c *Core) linkedInMessageDirections(ctx context.Context, conv linkedInArchiveConversation) (map[int64]bool, error) {
	rows, err := c.Store.DB.QueryContext(ctx, `
		SELECT ts/1000,MIN(from_me)
		FROM most_item WHERE conversation_id=? AND kind='message' AND relation_type=''
			AND (from_me=1 OR sender_identity_id=?) AND send_status NOT IN ('pending','failed')
		GROUP BY ts/1000 HAVING COUNT(*)=1`, conv.rowID, conv.peerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	directions := map[int64]bool{}
	for rows.Next() {
		var ts int64
		var fromMe bool
		if err = rows.Scan(&ts, &fromMe); err != nil {
			return nil, err
		}
		directions[ts] = fromMe
	}
	return directions, rows.Err()
}

func linkedInArchiveParticipants(messages []store.LinkedInArchiveEntry, live map[int64]bool) linkedInArchivePair {
	count := map[int64]int{}
	for _, row := range messages {
		count[row.Timestamp/1000]++
	}
	var pair linkedInArchivePair
	for _, row := range messages {
		ts := row.Timestamp / 1000
		fromMe, exists := live[ts]
		if !exists || count[ts] != 1 {
			continue
		}
		from, to := store.LinkedInProfileSlug(row.FromURL), store.LinkedInProfileSlug(row.ToURL)
		if from == "" || to == "" || from == to {
			continue
		}
		if !fromMe {
			from, to = to, from
		}
		match := linkedInArchivePair{owner: from, peer: to}
		if pair.peer != "" && pair != match {
			return linkedInArchivePair{}
		}
		pair = match
	}
	if pair.peer == "" {
		return pair
	}
	for _, row := range messages {
		from, to := store.LinkedInProfileSlug(row.FromURL), store.LinkedInProfileSlug(row.ToURL)
		if from != "" && from != pair.peer && from != pair.owner ||
			to != "" && to != pair.peer && to != pair.owner {
			return linkedInArchivePair{}
		}
	}
	return pair
}

type linkedInChatArchiveInfo struct {
	AccountID    string `json:"account_id"`
	Conversation string `json:"conversation"`
	Messages     int    `json:"messages"`
}

func (c *Core) linkedInChatArchive(ctx context.Context, conversationID int64) (*linkedInChatArchiveInfo, error) {
	conv, err := c.Store.GetConversation(ctx, conversationID)
	if err != nil || conv == nil || conv.Network != "linkedin" {
		return nil, err
	}
	bridge, portal, ok := localmx.ParseRoomID(id.RoomID(conv.NativeID))
	if !ok || bridge != "linkedin" || localmx.AccountID(bridge, portal.Receiver) != conv.AccountID {
		return nil, nil
	}
	match := linkedInConv.FindStringSubmatch(string(portal.ID))
	if len(match) != 2 {
		return nil, nil
	}
	info := &linkedInChatArchiveInfo{AccountID: conv.AccountID, Conversation: match[1]}
	err = c.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_linkedin_archive
		WHERE account_id=? AND kind=? AND json_extract(data,'$.conversation')=?`,
		info.AccountID, store.LinkedInArchiveMessage, info.Conversation).Scan(&info.Messages)
	if err != nil || info.Messages == 0 {
		return nil, err
	}
	return info, nil
}
