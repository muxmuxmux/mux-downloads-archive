package graph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const SourceInstagramStories = "ig.stories"

const storyMediaSpacing = 3 * time.Second

func init() {
	Sources = append(Sources, Source{ID: SourceInstagramStories, Name: "Instagram stories and Notes",
		Group: "Stories and statuses", Reads: "Active stories and inbox Notes through the linked Instagram account.",
		Gives: "Active items in the person's story viewer.", Class: "yellow",
		Handling: "ingest", Hosts: []string{"Instagram"}, Needs: "Instagram", DefaultOn: true, Stored: true})
}

// InstagramStory is the on-device projection. Provider media URLs are deliberately transient.
type InstagramStory = ProviderStory

type ProviderStory struct {
	Story
	Author   string
	Identity string
	Reel     string
	Media    string
	Audience *int
}

func (g *Graph) SaveInstagramStories(ctx context.Context, account string, stories []InstagramStory, complete bool) error {
	return g.saveProviderStories(ctx, SourceInstagramStories, account, stories, complete)
}

func (g *Graph) saveProviderStories(ctx context.Context, source, account string, stories []ProviderStory, complete bool) error {
	if !g.SourceOn(ctx, source) {
		return nil
	}
	db, err := g.conn(true)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = deleteObservations(ctx, tx, `source = ? AND account_id = ? AND json_extract(raw, '$.expire') <= ?`,
		source, account, g.now().UnixMilli()); err != nil {
		return err
	}
	previous, err := readProviderAccountStories(ctx, tx, source, account)
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(stories))
	for _, story := range stories {
		if story.Expire <= g.now().UnixMilli() {
			continue
		}
		if story.Reel != "" && story.Media == "" {
			resolved := false
			for _, old := range previous {
				if old.Reel == story.Reel && old.Author == story.Author && old.Media != "" && old.TS == story.TS {
					resolved = true
					break
				}
			}
			if resolved {
				for key, old := range previous {
					if old.Reel == story.Reel && old.Author == story.Author && old.Media != "" {
						keep[key] = true
					}
				}
				continue
			}
		}
		keep[story.Key] = true
		if old := previous[story.Key]; story.Stub && old.BlobRef != "" {
			story.BlobRef, story.Kind, story.Text, story.Mime, story.Stub =
				old.BlobRef, old.Kind, old.Text, old.Mime, false
		}
		if _, err = deleteObservations(ctx, tx, `source = ? AND account_id = ? AND source_ref = ?`,
			source, account, story.Key); err != nil {
			return err
		}
		raw, err := json.Marshal(story)
		if err != nil {
			return err
		}
		var fields map[string]any
		if err = json.Unmarshal(raw, &fields); err != nil {
			return err
		}
		_, _, err = addObservation(ctx, tx, &Observation{Source: source, AccountID: account,
			SourceRef: story.Key, ObservedTS: story.TS, Extractor: source, ExtractorVersion: 1, Raw: fields})
		if err != nil {
			return err
		}
	}
	if complete {
		for key, old := range previous {
			if old.Reel == "" || keep[key] {
				continue
			}
			if _, err = deleteObservations(ctx, tx, `source = ? AND account_id = ? AND source_ref = ?`,
				source, account, key); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func readProviderAccountStories(ctx context.Context, tx *sql.Tx, source, account string) (map[string]InstagramStory, error) {
	rows, err := tx.QueryContext(ctx, `SELECT raw FROM g_observation WHERE source = ? AND account_id = ?`,
		source, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stories := map[string]InstagramStory{}
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var story InstagramStory
		if json.Unmarshal([]byte(raw), &story) == nil {
			stories[story.Key] = story
		}
	}
	return stories, rows.Err()
}

func (g *Graph) instagramStories(ctx context.Context, accounts map[string]bool, visit func(string, string, InstagramStory)) error {
	return g.providerStories(ctx, SourceInstagramStories, "instagram", accounts, visit)
}

func (g *Graph) providerStories(ctx context.Context, source, network string, accounts map[string]bool, visit func(string, string, ProviderStory)) error {
	if !g.SourceOn(ctx, source) {
		return nil
	}
	db, err := g.conn(true)
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT account_id, raw FROM g_observation
		WHERE source = ? AND json_extract(raw, '$.expire') > ?`, source, g.now().UnixMilli())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var account, raw string
		if err = rows.Scan(&account, &raw); err != nil {
			return err
		}
		if accounts != nil && !accounts[account] {
			continue
		}
		var story InstagramStory
		if json.Unmarshal([]byte(raw), &story) == nil {
			story.CanMarkSeen = story.Reel != "" && story.Media != "" && !story.Stub && story.BlobRef != "" && !story.Viewed
			visit(account, network+"/"+story.Identity, story)
		}
	}
	return rows.Err()
}

func (g *Graph) InstagramStoryForLoad(ctx context.Context, personID int64, key string, accounts map[string]bool) (string, InstagramStory, error) {
	stories, err := g.PersonStoriesInAccounts(ctx, personID, accounts)
	if err != nil {
		return "", InstagramStory{}, err
	}
	for _, story := range stories {
		if story.Key != key || story.Network != "instagram" || !story.Stub {
			continue
		}
		var account string
		var target InstagramStory
		err = g.instagramStories(ctx, accounts, func(a, _ string, s InstagramStory) {
			if s.Key == key {
				account, target = a, s
			}
		})
		if err != nil {
			return "", InstagramStory{}, err
		}
		if account != "" {
			return account, target, nil
		}
	}
	return "", InstagramStory{}, sql.ErrNoRows
}

func (g *Graph) InstagramRefreshStart(ctx context.Context, account string, manual bool) (bool, error) {
	now := g.now()
	if now.Before(g.metaTime(ctx, "ig/stop/"+account)) {
		return false, nil
	}
	const manualSpacing = 5 * time.Minute
	key := "ig/refresh/" + account
	firstKey := "ig/first/" + account
	last := g.metaTime(ctx, key)
	first := g.metaTime(ctx, firstKey)
	spacing := time.Hour
	if manual {
		spacing = manualSpacing
	} else {
		if first.IsZero() {
			// Older versions used the refresh marker for both scheduling and attempts.
			return false, g.setMetaTime(ctx, firstKey, now)
		}
		if now.Before(first.Add(time.Minute)) {
			return false, nil
		}
		if last.Before(first) {
			// An ambiguous legacy attempt gets one shorter interval after upgrade.
			spacing = manualSpacing
		}
	}
	if now.Before(last.Add(spacing)) {
		return false, nil
	}
	if first.IsZero() {
		if err := g.setMetaTime(ctx, firstKey, now); err != nil {
			return false, err
		}
	}
	return true, g.setMetaTime(ctx, key, now)
}

func (g *Graph) InstagramReadAllowed(ctx context.Context, account string) bool {
	return !g.now().Before(g.metaTime(ctx, "ig/stop/"+account))
}

func (g *Graph) InstagramStoryMediaDelay(ctx context.Context, account string) time.Duration {
	return g.metaTime(ctx, "ig/media/"+account).Add(storyMediaSpacing).Sub(g.now())
}

func (g *Graph) InstagramMediaReadStart(ctx context.Context, account string) (bool, error) {
	now := g.now()
	key := "ig/media/" + account
	if !g.InstagramReadAllowed(ctx, account) || now.Before(g.metaTime(ctx, key).Add(storyMediaSpacing)) {
		return false, nil
	}
	return true, g.setMetaTime(ctx, key, now)
}

func (g *Graph) InstagramStop(ctx context.Context, account string, delay time.Duration) error {
	if delay <= 0 {
		return errors.New("invalid Instagram backoff")
	}
	return g.setMetaTime(ctx, "ig/stop/"+account, g.now().Add(delay))
}

func (g *Graph) RemoveInstagramStoryStub(ctx context.Context, account, key string) error {
	db, err := g.conn(true)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM g_observation WHERE source = ? AND account_id = ? AND source_ref = ?
		AND json_extract(raw, '$.stub') = 1`, SourceInstagramStories, account, key)
	return err
}

func (g *Graph) instagramSeenTarget(ctx context.Context, key string, accounts map[string]bool) (*SeenTarget, error) {
	var account, anchor string
	var target InstagramStory
	err := g.instagramStories(ctx, accounts, func(a, subject string, story InstagramStory) {
		if story.Key == key && story.CanMarkSeen {
			account, anchor, target = a, subject, story
		}
	})
	if err != nil || account == "" {
		return nil, errUnknown("story", "")
	}
	persons, err := g.loadPeople(ctx, nil, []string{"instagram"})
	if err != nil {
		return nil, err
	}
	person := persons.byAnchor[anchor]
	if person == nil {
		return nil, errUnknown("story", "")
	}
	items, err := g.PersonStoriesInAccounts(ctx, person.ID, accounts)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.Key == key && item.CanMarkSeen {
			return &SeenTarget{Network: "instagram", AccountID: account, ItemNativeID: target.Media,
				InstagramOwner: target.Author, InstagramReel: target.Reel,
				InstagramTaken: item.TS, Expires: item.Expire}, nil
		}
	}
	return nil, errUnknown("story", "")
}
