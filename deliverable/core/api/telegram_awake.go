package api

import (
	"context"
	"time"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/networks"
)

// telegramAwakeEvery is how often Telegram is pinged while the phone is awake anyway, under its
// ~115 s idle timeout (chat-networks.md "Telegram keepalive"). A Go timer stops while the CPU
// sleeps, so this never wakes the phone; the wake policy's checks do that.
const telegramAwakeEvery = 90 * time.Second

// telegramAwakeLoop pings Telegram's connections every telegramAwakeEvery while the core runs, so a
// connection gotd reopened after a drop is not closed again as idle two minutes later.
func (c *Core) telegramAwakeLoop() {
	defer c.peopleWG.Done()
	runAwakeTicker(c.ctx, telegramAwakeEvery, func() { c.pingAwake("telegram") })
}

// runAwakeTicker calls fn every interval until ctx ends. Its ticks only come while the CPU runs.
func runAwakeTicker(ctx context.Context, every time.Duration, fn func()) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}

// pingAwake sends network's plain wake ping to each of its logged-in connections and ignores the
// answer: an unanswered ping is the keepalive pass's to act on (wakeConnections). It returns how
// many connections it pinged.
func (c *Core) pingAwake(network string) int {
	var wake func(context.Context, *bridgev2.UserLogin) networks.WakeResult
	var logins []*bridgev2.UserLogin
	c.mu.Lock()
	if h := c.bridges[network]; h != nil && h.running && h.net != nil && h.net.Wake != nil {
		wake = h.net.Wake
		for _, login := range h.br.GetAllCachedUserLogins() {
			if login.Client != nil {
				logins = append(logins, login)
			}
		}
	}
	c.mu.Unlock()
	if wake == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(c.ctx, wakeTimeout)
	defer cancel()
	for _, login := range logins {
		wake(ctx, login)
	}
	return len(logins)
}
