package graph

import (
	"context"
	"database/sql"
	"time"
)

const SourceMessengerStories = "fb.stories"

func init() {
	Sources = append(Sources, Source{ID: SourceMessengerStories, Name: "Messenger and Facebook stories",
		Group: "Stories and statuses", Reads: "Active stories and available Notes through the linked Messenger account.",
		Gives: "Active items in the person's story viewer.", Class: "yellow", Handling: "ingest",
		Hosts: []string{"Facebook"}, Needs: "Messenger", DefaultOn: true, Stored: true})
}

func (g *Graph) metaStories(ctx context.Context, accounts map[string]bool, visit func(string, string, ProviderStory)) error {
	if err := g.instagramStories(ctx, accounts, visit); err != nil {
		return err
	}
	return g.providerStories(ctx, SourceMessengerStories, "messenger", accounts, visit)
}

func (g *Graph) SaveMessengerStories(ctx context.Context, account string, stories []ProviderStory) error {
	return g.saveProviderStories(ctx, SourceMessengerStories, account, stories, false)
}

func (g *Graph) MessengerStoryForLoad(ctx context.Context, personID int64, key string, accounts map[string]bool) (string, ProviderStory, error) {
	visible, err := g.PersonStoriesInAccounts(ctx, personID, accounts)
	if err != nil {
		return "", ProviderStory{}, err
	}
	for _, item := range visible {
		if item.Key != key || item.Network != "messenger" || !item.Stub {
			continue
		}
		var account string
		var target ProviderStory
		err = g.providerStories(ctx, SourceMessengerStories, "messenger", accounts, func(a, _ string, story ProviderStory) {
			if story.Key == key {
				account, target = a, story
			}
		})
		if err != nil || account != "" {
			return account, target, err
		}
	}
	return "", ProviderStory{}, sql.ErrNoRows
}

func (g *Graph) MessengerStoryMediaDelay(ctx context.Context, account string) time.Duration {
	return g.metaTime(ctx, "fb/story/media/"+account).Add(storyMediaSpacing).Sub(g.now())
}

func (g *Graph) MessengerStoryReadStart(ctx context.Context, account string, media bool) (bool, error) {
	return g.messengerStoryReadStart(ctx, account, media, false)
}

// MessengerStoryManualStart spaces a user-requested tray read five minutes after the last tray
// read, keeping the same challenge stop, backoff and first-minute grace as the hourly poll.
func (g *Graph) MessengerStoryManualStart(ctx context.Context, account string) (bool, error) {
	return g.messengerStoryReadStart(ctx, account, false, true)
}

func (g *Graph) messengerStoryReadStart(ctx context.Context, account string, media, manual bool) (bool, error) {
	now := g.now()
	if !g.metaTime(ctx, "fb/story/challenge/"+account).IsZero() || now.Before(g.metaTime(ctx, "fb/story/backoff/"+account)) {
		return false, nil
	}
	key, spacing := "fb/story/poll/"+account, time.Hour
	if manual {
		spacing = 5 * time.Minute
	}
	if media {
		key, spacing = "fb/story/media/"+account, storyMediaSpacing
	} else {
		firstKey := "fb/story/first/" + account
		first := g.metaTime(ctx, firstKey)
		if first.IsZero() {
			return false, g.setMetaTime(ctx, firstKey, now)
		}
		if now.Before(first.Add(time.Minute)) {
			return false, nil
		}
	}
	if now.Before(g.metaTime(ctx, key).Add(spacing)) {
		return false, nil
	}
	return true, g.setMetaTime(ctx, key, now)
}

func (g *Graph) MessengerStoryStop(ctx context.Context, account string, delay time.Duration, challenge bool) error {
	if challenge {
		return g.setMetaTime(ctx, "fb/story/challenge/"+account, g.now())
	}
	return g.setMetaTime(ctx, "fb/story/backoff/"+account, g.now().Add(delay))
}

func (g *Graph) messengerStorySeenTarget(ctx context.Context, key string, accounts map[string]bool) (*SeenTarget, error) {
	var target *SeenTarget
	err := g.providerStories(ctx, SourceMessengerStories, "messenger", accounts, func(account, _ string, story ProviderStory) {
		if story.Key == key && !story.Stub && !story.Viewed && story.BlobRef != "" && story.Reel != "" && story.Media != "" {
			target = &SeenTarget{Network: "messenger", AccountID: account, MessengerBucketID: story.Reel,
				MessengerStoryID: story.Media, Expires: story.Expire}
		}
	})
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, sql.ErrNoRows
	}
	return target, nil
}
