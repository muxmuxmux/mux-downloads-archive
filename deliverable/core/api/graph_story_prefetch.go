package api

import (
	"context"
	"strings"
	"sync"
	"time"
)

type storyPrefetchRequest struct {
	Viewer        string `json:"viewer"`
	ProfileID     string `json:"profile_id"`
	ActiveProfile string `json:"active_profile_id"`
	PersonID      int64  `json:"person_id"`
	Key           string `json:"key"`
	CurrentKey    string `json:"current_key"`
}

type storyPrefetch struct {
	mu  sync.Mutex
	job *storyPrefetchJob
}

type storyPrefetchJob struct {
	request storyPrefetchRequest
	cancel  context.CancelFunc
	done    chan struct{}
	loaded  bool // written before done closes
}

func (c *Core) setStoryPrefetch(p storyPrefetchRequest) {
	if p.Viewer == "" || p.ActiveProfile == "" || (p.ProfileID != "" && p.ProfileID != p.ActiveProfile) ||
		c.checkCompareProfile(c.ctx, p.ActiveProfile) != nil {
		return
	}
	job, ctx := c.storyPrefetch.update(c.ctx, p)
	if job == nil {
		return
	}
	// This request returns before the provider answers. Keep shutdown aware of its worker.
	c.callWG.Add(1)
	go func() {
		defer c.callWG.Done()
		defer close(job.done)
		defer job.cancel()
		job.loaded = c.readPrefetchedStory(ctx, p)
	}()
}

func (f *storyPrefetch) update(ctx context.Context, p storyPrefetchRequest) (*storyPrefetchJob, context.Context) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if previous := f.job; previous != nil {
		if previous.request.Viewer == p.Viewer && previous.request.ProfileID == p.ProfileID {
			if previous.request.Key == p.Key {
				return nil, nil // an already requested exact account/story
			}
			if previous.request.Key == p.CurrentKey {
				select {
				case <-previous.done:
				default:
					return nil, nil // the story became current; let its read finish
				}
			}
		}
		previous.cancel()
		f.job = nil
	}
	if p.PersonID <= 0 || (!strings.HasPrefix(p.Key, "fb:") && !strings.HasPrefix(p.Key, "ig:")) {
		return nil, nil
	}
	// The request runs on a viewer-issued lease because Core.Call is also used over JNI.
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	f.job = &storyPrefetchJob{request: p, cancel: cancel, done: make(chan struct{})}
	return f.job, ctx
}

func (f *storyPrefetch) cancel(viewer string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.job != nil && f.job.request.Viewer == viewer {
		f.job.cancel()
		f.job = nil
	}
}

func (f *storyPrefetch) wait(ctx context.Context, profile string, person int64, key string) bool {
	f.mu.Lock()
	job := f.job
	f.mu.Unlock()
	if job == nil || job.request.ProfileID != profile || job.request.PersonID != person || job.request.Key != key {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-job.done:
		return job.loaded
	}
}

func (c *Core) readPrefetchedStory(ctx context.Context, p storyPrefetchRequest) bool {
	accounts, _, err := c.reads.ProfileAccounts(ctx, p.ActiveProfile)
	if err != nil {
		return false
	}
	messenger := strings.HasPrefix(p.Key, "fb:")
	var wait time.Duration
	if messenger {
		account, _, err := c.graph.MessengerStoryForLoad(ctx, p.PersonID, p.Key, accounts)
		if err != nil {
			return false
		}
		wait = c.graph.MessengerStoryMediaDelay(ctx, account)
	} else {
		account, _, err := c.graph.InstagramStoryForLoad(ctx, p.PersonID, p.Key, accounts)
		if err != nil {
			return false
		}
		wait = c.graph.InstagramStoryMediaDelay(ctx, account)
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
		}
	}
	if ctx.Err() != nil || c.checkCompareProfile(ctx, p.ActiveProfile) != nil {
		return false
	}
	accounts, _, err = c.reads.ProfileAccounts(ctx, p.ActiveProfile)
	if err != nil {
		return false
	}
	if messenger {
		return c.loadMessengerStory(ctx, p.PersonID, p.Key, accounts) == nil
	}
	return c.loadInstagramStory(ctx, p.PersonID, p.Key, accounts) == nil
}
