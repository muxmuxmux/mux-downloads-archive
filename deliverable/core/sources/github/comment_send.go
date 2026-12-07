package github

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"most/core/store"
)

type commentSnapshot struct {
	Route      store.GitHubThreadRef
	Discussion string
	Comment    Payload
}

// Reply saves the actual Markdown before attempting one post to the resolved thread.
func (a *Account) Reply(ctx context.Context, conv *store.Conversation, text string, replyTo *store.Item) (*store.Item, error) {
	return a.sendComment(ctx, conv, text, replyTo, true)
}

// RetainOfflineReply records a definite local failure without making a request.
func (a *Account) RetainOfflineReply(ctx context.Context, conv *store.Conversation, text string, replyTo *store.Item) (*store.Item, error) {
	return a.sendComment(ctx, conv, text, replyTo, false)
}

func (a *Account) sendComment(ctx context.Context, conv *store.Conversation, text string, replyTo *store.Item, online bool) (*store.Item, error) {
	body := strings.TrimSpace(text)
	if body == "" {
		return nil, errors.New("empty comment")
	}
	ts, r, err := a.Thread(ctx, conv)
	if err != nil {
		return nil, err
	}
	if r.AccountID != a.opts.AccountID || r.Number <= 0 || r.Type == "discussion" && ts.NodeID == "" {
		return nil, errors.New("this GitHub thread has no resolved post target")
	}
	if replyTo != nil {
		if replyTo.Kind != "github" || replyTo.Redacted || replyTo.AccountID != r.AccountID || replyTo.ConversationID != conv.ID ||
			strings.HasPrefix(replyTo.NativeID, r.NativeID()+"/"+store.GitHubLocalCommentPrefix) ||
			replyTo.SendStatus == "pending" || replyTo.SendStatus == "failed" || replyTo.SendStatus == "uncertain" {
			return nil, errors.New("the GitHub reply target is unavailable")
		}
		if _, err := DecodePayload(replyTo.Payload); err != nil {
			return nil, err
		}
		body = Quote(replyTo) + body
	}

	st := a.opts.Store
	unlock := st.LockGitHubComments(a.opts.AccountID)
	defer unlock()
	me := ghUser{Login: a.opts.Login}
	sender, err := a.identity(ctx, me)
	if err != nil {
		return nil, err
	}
	p := &Payload{Type: "comment", ThreadType: r.Type, Repo: r.FullName(), Number: r.Number, Author: me.Login, Body: body}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	it := &store.Item{
		AccountID: r.AccountID, ConversationID: conv.ID, Kind: "github",
		NativeID: a.itemNativeID(r, store.GitHubLocalCommentPrefix+rand.Text()),
		FromMe:   true, TS: a.opts.Now().UnixMilli(), Summary: Summary(p), Payload: raw, SendStatus: "pending",
	}
	if sender != 0 {
		it.SenderIdentityID = &sender
	}
	if !online {
		it.SendStatus, it.SendError = "failed", "The GitHub account is unavailable."
	}
	snapshot := commentSnapshot{Route: r, Discussion: ts.NodeID, Comment: *p}
	ctx, err = store.WithNativeSendSnapshot(ctx, snapshot)
	if err != nil {
		return nil, err
	}
	inserted, err := st.InsertHistoricalItem(ctx, it)
	if err != nil {
		return nil, err
	}
	if !inserted {
		return nil, errors.New("could not save the GitHub comment")
	}
	if a.opts.Sink != nil {
		saved := *it
		a.opts.Sink.ItemAdded(ctx, &saved, false)
	}
	if !online {
		return it, nil
	}

	return a.deliverComment(ctx, it, snapshot)
}

func (a *Account) RetrySend(ctx context.Context, conv *store.Conversation, item *store.Item, profileID string) (*store.Item, error) {
	st := a.opts.Store
	var snapshot commentSnapshot
	if err := st.NativeSendSnapshot(ctx, item.ID, profileID, &snapshot); err != nil {
		return nil, err
	}
	route := snapshot.Route
	if route.AccountID != a.opts.AccountID || item.AccountID != route.AccountID ||
		conv.AccountID != route.AccountID || conv.NativeID != route.NativeID() ||
		snapshot.Comment.Author != a.opts.Login {
		return nil, errors.New("the original GitHub submission identity is unavailable")
	}
	claimed, err := st.ClaimNativeSendRetry(ctx, item, profileID)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return st.GetItem(ctx, item.ID)
	}
	unlock := st.LockGitHubComments(a.opts.AccountID)
	defer unlock()
	if a.opts.Sink != nil {
		a.opts.Sink.ItemChanged(ctx, item.ConversationID, item.NativeID)
	}
	attempt := *item
	attempt.NativeSendAttempt++
	attempt.SendStatus, attempt.SendError, attempt.CanRetrySend = "pending", "", false
	return a.deliverComment(context.WithoutCancel(ctx), &attempt, snapshot)
}

func (a *Account) deliverComment(ctx context.Context, it *store.Item, snapshot commentSnapshot) (*store.Item, error) {
	st := a.opts.Store
	r, p := snapshot.Route, &snapshot.Comment
	suffix, created, err := a.postComment(ctx, r, snapshot.Discussion, p)
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err != nil {
		var rejected *commentNotPosted
		status, reason := "uncertain", ""
		if errors.As(err, &rejected) {
			status, reason = "failed", rejected.Error()
		}
		if _, saveErr := st.SetItemSendStatus(saveCtx, it.NativeID, status, reason); saveErr != nil {
			a.log.Warn().Err(saveErr).Msg("Could not record GitHub comment outcome")
			return it, nil
		}
		it.SendStatus, it.SendError = status, reason
		it.CanRetrySend = status == "failed" && it.ChatSendProfileID != ""
	} else {
		remoteID := a.itemNativeID(r, suffix)
		raw, _ := json.Marshal(p)
		posted := *it
		if sentAt, parseErr := time.Parse(time.RFC3339, created); parseErr == nil {
			posted.TS = sentAt.UnixMilli()
		}
		receiptErr := st.RecordGitHubCommentReceipt(saveCtx, it, remoteID)
		if saveErr := st.ConfirmGitHubComment(saveCtx, &posted, remoteID, Summary(p), raw); saveErr != nil {
			a.log.Warn().Err(saveErr).Msg("Could not promote the saved GitHub comment")
			status := "sent"
			if receiptErr != nil {
				a.log.Warn().Err(receiptErr).Msg("Could not save the GitHub comment receipt")
				status = "uncertain"
			}
			if _, statusErr := st.SetItemSendStatus(saveCtx, it.NativeID, status, ""); statusErr == nil {
				it.SendStatus = status
			}
		} else {
			it.NativeID, it.SendStatus, it.Summary, it.Payload, it.TS = remoteID, "sent", Summary(p), raw, posted.TS
			it.CanRetrySend = false
		}
		if saveErr := a.markDirectInvolvement(saveCtx, r); saveErr != nil {
			a.log.Warn().Err(saveErr).Msg("Could not save GitHub participation evidence")
		}
	}
	if a.opts.Sink != nil {
		a.opts.Sink.ItemChanged(saveCtx, it.ConversationID, it.NativeID)
	}
	return it, nil
}

type commentNotPosted struct{ reason string }

func (e *commentNotPosted) Error() string { return e.reason }

func (a *Account) postComment(ctx context.Context, r store.GitHubThreadRef, discussion string, p *Payload) (string, string, error) {
	if r.Type == "discussion" {
		var out struct {
			AddDiscussionComment struct {
				Comment gqlComment `json:"comment"`
			} `json:"addDiscussionComment"`
		}
		err := a.client.graphQL(ctx, `mutation($id: ID!, $body: String!) { addDiscussionComment(input: {discussionId: $id, body: $body}) { comment { `+gqlFields+` } } }`,
			map[string]any{"id": discussion, "body": p.Body}, &out, true)
		c := out.AddDiscussionComment.Comment
		if c.ID == "" {
			if err == nil {
				err = errors.New("GitHub did not return a discussion comment ID")
			}
			return "", "", err
		}
		p.ID, p.NodeID, p.URL, p.UpdatedAt = c.DatabaseID, c.ID, c.URL, c.UpdatedAt
		return "comment/" + c.ID, c.CreatedAt, nil
	}
	resp, err := a.client.do(ctx, Request{Method: http.MethodPost, Path: repoPath(r) + "/issues/" + strconv.Itoa(r.Number) + "/comments",
		Body: map[string]string{"body": p.Body}}, true)
	if err != nil {
		return "", "", err
	}
	var c ghComment
	if err := json.Unmarshal(resp.Body, &c); err != nil {
		return "", "", err
	}
	if c.ID <= 0 {
		return "", "", errors.New("GitHub did not return a comment ID")
	}
	p.ID, p.NodeID, p.URL, p.UpdatedAt = c.ID, c.NodeID, c.HTMLURL, c.UpdatedAt
	return "comment/" + itoa(c.ID), c.CreatedAt, nil
}

// markDirectInvolvement records only the posting evidence, preserving current sync state.
func (a *Account) markDirectInvolvement(ctx context.Context, r store.GitHubThreadRef) error {
	_, err := a.opts.Store.DB.ExecContext(ctx, `INSERT INTO most_source_state (account_id, key, value)
		VALUES (?, ?, '{"direct_involvement":true}')
		ON CONFLICT(account_id, key) DO UPDATE SET value = json_set(most_source_state.value, '$.direct_involvement', json('true'))`,
		a.opts.AccountID, threadKey(r))
	return err
}
