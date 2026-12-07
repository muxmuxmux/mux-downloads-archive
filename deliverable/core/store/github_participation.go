package store

import (
	"context"
	"errors"
	"slices"
)

const GitHubDiscussionRelation = "discussion"

// A real issue or pull request author recorded by the authenticated account's Inbox.
// Notification metadata, requested reviewers, mentions and unsubmitted reviews are absent here.
const githubDiscussionEvidence = `WITH authors AS MATERIALIZED (
	SELECT DISTINCT c.id AS conversation_id,c.native_id AS thread,c.account_id,
		i.id AS identity_id,i.native_id AS login,a.login_id AS owner,it.from_me
	FROM most_account a JOIN most_conversation c ON c.account_id=a.id
	JOIN most_item it ON it.conversation_id=c.id AND it.account_id=c.account_id
	JOIN most_identity i ON i.id=it.sender_identity_id AND i.network='github'
	WHERE a.network='github' AND a.login_id<>'' AND a.state<>'UNCONFIGURED'
	AND (?='' OR a.id=?) AND (?=0 OR c.id=?)
	AND substr(c.native_id,1,length(a.id)+1)=a.id||'/' AND it.kind='github'
	AND i.native_id<>'' AND lower(i.native_id)<>'ghost' AND lower(i.native_id) NOT LIKE '%[bot]'
	AND ` + searchableItemSQL + `
	AND CASE WHEN json_valid(it.payload) THEN
		json_extract(it.payload,'$.thread_type') IN ('issue','pull')
		AND lower(json_extract(it.payload,'$.author'))=lower(i.native_id)
		AND (json_extract(it.payload,'$.type') IN ('opening','comment','review_comment')
			OR (json_extract(it.payload,'$.type')='review' AND (
				upper(json_extract(it.payload,'$.review_state')) IN ('APPROVED','CHANGES_REQUESTED')
				OR (upper(json_extract(it.payload,'$.review_state'))='COMMENTED' AND trim(json_extract(it.payload,'$.body'))<>''))))
	END
), shared AS (
	SELECT DISTINCT peer.conversation_id,peer.thread,peer.account_id,peer.identity_id,peer.login
	FROM authors peer WHERE peer.from_me=0 AND lower(peer.login)<>lower(peer.owner)
	AND EXISTS (SELECT 1 FROM authors mine WHERE mine.conversation_id=peer.conversation_id
		AND mine.from_me=1 AND lower(mine.login)=lower(mine.owner))
)`

type GitHubDiscussionParticipant struct {
	ConversationID, IdentityID, PersonID int64
	AccountID, Login, Repo               string
	Number                               int
}

// GitHubDiscussionParticipants returns the peers in saved issues or pull requests the account
// actually participated in. Empty account and zero conversation read all authorized saved rows.
func (s *Store) GitHubDiscussionParticipants(ctx context.Context, accountID string, conversationID int64) ([]GitHubDiscussionParticipant, error) {
	return gitHubDiscussionParticipants(ctx, s.queryer(), accountID, conversationID)
}

// GitHubDiscussionParticipantsInProfile never uses another account's qualifying participation.
func (s *Store) GitHubDiscussionParticipantsInProfile(ctx context.Context, profileID string) ([]GitHubDiscussionParticipant, error) {
	people, err := s.GitHubDiscussionParticipants(ctx, "", 0)
	if err != nil || profileID == "" || profileID == EverythingProfile {
		return people, err
	}
	accounts, _, err := s.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	convs, _, err := s.ProfileScope(ctx, profileID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(people, func(p GitHubDiscussionParticipant) bool {
		return !accounts[p.AccountID] || !convs[p.ConversationID]
	}), nil
}

func gitHubDiscussionParticipants(ctx context.Context, q readQueryer, accountID string, conversationID int64) ([]GitHubDiscussionParticipant, error) {
	rows, err := q.QueryContext(ctx, githubDiscussionEvidence+`
		SELECT shared.conversation_id,shared.thread,shared.account_id,shared.identity_id,shared.login,COALESCE(pi.person_id,0)
		FROM shared LEFT JOIN most_person_identity pi ON pi.identity_id=shared.identity_id
		ORDER BY shared.conversation_id,shared.login,pi.person_id`, accountID, accountID, conversationID, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GitHubDiscussionParticipant
	for rows.Next() {
		var p GitHubDiscussionParticipant
		var thread string
		if err := rows.Scan(&p.ConversationID, &thread, &p.AccountID, &p.IdentityID, &p.Login, &p.PersonID); err != nil {
			return nil, err
		}
		ref, ok := ParseGitHubNativeID(thread)
		if ok && ref.AccountID == p.AccountID && (ref.Type == "issue" || ref.Type == "pull") {
			p.Repo, p.Number = ref.FullName(), ref.Number
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// ReconcileGitHubDiscussions promotes exact participation and preserves old imported evidence
// as discovery. Only the selected account's derived GitHub directory rows can change.
func (s *Store) ReconcileGitHubDiscussions(ctx context.Context, accountID string) (int, error) {
	if accountID == "" {
		return 0, errors.New("a GitHub account is required")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	participants, err := gitHubDiscussionParticipants(ctx, tx, accountID, 0)
	if err != nil {
		return 0, err
	}
	seen := make(map[int64]bool)
	added := false
	for _, p := range participants {
		if seen[p.IdentityID] {
			continue
		}
		seen[p.IdentityID] = true
		var known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM most_identity_source
			WHERE identity_id=? AND account_id=? AND origin='directory' AND relation=?)`, p.IdentityID, accountID, GitHubDiscussionRelation).Scan(&known); err != nil {
			return 0, err
		}
		if known {
			continue
		}
		if err := addIdentitySource(ctx, tx, p.IdentityID, accountID, OriginDirectory, GitHubDiscussionRelation, 0); err != nil {
			return 0, err
		}
		added = true
	}
	// Downgrade historical contact inference while leaving original source observations and
	// author identities available to Search and the timeline.
	res, err := tx.ExecContext(ctx, `UPDATE most_identity_source SET relation='observed'
		WHERE account_id=? AND origin='directory' AND relation IN ('collaborator','team','org_member')
		AND EXISTS (SELECT 1 FROM most_identity i WHERE i.id=identity_id AND i.network='github')`, accountID)
	if err != nil {
		return 0, err
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if added || changed != 0 {
		s.identityChanged(0)
	}
	return len(seen), nil
}
