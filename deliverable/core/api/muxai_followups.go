package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"most/core/muxai"
	"most/core/muxfollowup"
	"most/core/muxrules"
	"most/core/store"
	"most/core/toolbroker"
)

// The mux assistant's scheduled follow-ups (mux-ai.md "Scheduled follow-ups"): saved from the
// user's own words in the mux chat, fired by Core's timer as exact schedules, and run as
// background turns whose result is posted in the mux chat.

type muxAIFollowupsState struct {
	once sync.Once
	svc  *muxfollowup.Service
	err  error

	mu sync.Mutex
	// turnText is each live interactive turn's composer text, the only source of an instruction.
	turnText map[string]string
}

func (c *Core) muxAIFollowups() (*muxfollowup.Service, error) {
	f := &c.muxaiFollowups
	f.once.Do(func() {
		f.svc, f.err = muxfollowup.New(muxfollowup.Options{DB: c.Store.DB, Now: c.now,
			Zone: func() string { return zoneName(c.location()) }, Changed: c.muxAIFollowupChanged})
		if f.err == nil {
			f.err = muxfollowup.RegisterTools(c.muxAIBroker(), f.svc, c.muxAITurnText)
		}
	})
	return f.svc, f.err
}

// zoneName is the IANA name of loc. The process's local zone reports "Local", so its name comes
// from TZ or the /etc/localtime link, else UTC.
func zoneName(loc *time.Location) string {
	if loc != nil {
		if n := loc.String(); n != "" && n != "Local" {
			return n
		}
	}
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); tz != "" {
		if _, err := time.LoadLocation(tz); err == nil {
			return tz
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if i := strings.Index(target, "zoneinfo/"); i >= 0 {
			if name := target[i+len("zoneinfo/"):]; name != "" {
				if _, err := time.LoadLocation(name); err == nil {
					return name
				}
			}
		}
	}
	return "UTC"
}

// setMuxAITurnText records an interactive turn's composer text for the follow-up tools.
func (c *Core) setMuxAITurnText(turnID, text string) {
	f := &c.muxaiFollowups
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.turnText == nil {
		f.turnText = map[string]string{}
	}
	f.turnText[turnID] = text
}

func (c *Core) clearMuxAITurnText(turnID string) {
	f := &c.muxaiFollowups
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.turnText, turnID)
}

// muxAITurnText is the composer text of the live interactive turn turnID.
func (c *Core) muxAITurnText(turnID string) (string, bool) {
	f := &c.muxaiFollowups
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.turnText[turnID]
	return t, ok
}

// muxAIFollowupChanged posts the follow-up card with the exact stored instruction and tells the
// app and the platform's alarm.
func (c *Core) muxAIFollowupChanged(ctx context.Context, ev muxfollowup.Event) {
	f := ev.Followup
	var text string
	switch ev.Kind {
	case "created":
		text = fmt.Sprintf("Follow-up set for %s: %q", muxfollowup.Describe(f), f.Instruction)
	case "edited":
		text = fmt.Sprintf("Follow-up changed, now %s: %q", muxfollowup.Describe(f), f.Instruction)
	case "cancelled":
		text = fmt.Sprintf("Follow-up cancelled: %q", f.Instruction)
	}
	if text != "" {
		card := muxai.Item{ID: "fu_" + newMuxAIRandom(), Kind: muxai.KindCard, Trust: muxai.TrustHostCard, Text: text}
		card.Result, _ = json.Marshal(map[string]any{"card": "followup", "followup_id": f.ID, "event": ev.Kind,
			"due_ts": f.DueTS, "zone": f.Zone, "local": f.Local, "instruction": f.Instruction})
		if h, err := c.muxAIHistory(); err == nil {
			_ = h.Append(ctx, card)
		}
	}
	c.publishMuxAIFollowups(f.Profile)
}

func (c *Core) publishMuxAIFollowups(profile string) {
	c.publish(map[string]any{"type": "muxai.followups.changed", "profile_id": profile})
	c.publishNextTimer()
}

// nextMuxAIFollowupDue is the earliest active follow-up, an exact schedule of the core's timer.
func (c *Core) nextMuxAIFollowupDue() int64 {
	svc, err := c.muxAIFollowups()
	if err != nil {
		return 0
	}
	due, err := svc.NextDue(c.ctx)
	if err != nil {
		return 0
	}
	return due
}

// fireMuxAIFollowups claims every due follow-up once and runs each in the background. A missed
// recurring follow-up runs once and moves past now; a missed one-time follow-up runs late.
func (c *Core) fireMuxAIFollowups() {
	svc, err := c.muxAIFollowups()
	if err != nil || c.ctx.Err() != nil {
		return
	}
	runs, err := svc.Claim(c.ctx)
	if err != nil && c.ctx.Err() == nil {
		c.log.Warn().Str("class", "muxai_followups").Msg("Could not claim due follow-ups")
	}
	_ = svc.Prune(c.ctx)
	profiles := map[string]bool{}
	for _, r := range runs {
		profiles[r.Followup.Profile] = true
		c.peopleWG.Add(1)
		go func() {
			defer c.peopleWG.Done()
			c.runMuxAIFollowup(r)
		}()
	}
	for p := range profiles {
		c.publishMuxAIFollowups(p)
	}
}

// muxAIFollowupInstructions adds what a scheduled run may do to the mux assistant's instructions.
const muxAIFollowupInstructions = muxAIInstructions + `

This turn is a scheduled follow-up the user set earlier; they are not in the chat right now. The user's message is their own instruction, saved when they asked. Do what it asks with the tools you have and report the result briefly. You cannot ask the user anything in this turn. When the instruction asks you to send or reply and you have mux.send_message or mux.send_email, call it directly; do not ask first and do not just write the text here. Report only the outcome the tool returned: never say something was sent unless the result says so, and never send again after a failed or unclear result. If the tool says the send needs the user's tap (a network or an Incognito chat that always needs one), or the instruction needs an action you have no tool for here, such as sending, drafting or changing something, call mux.needs_tap with the kind of action and say in one sentence what you would do; the user can then ask for it.`

// runMuxAIFollowup runs one claimed follow-up as a background turn and posts its cards.
func (c *Core) runMuxAIFollowup(run muxfollowup.Run) {
	ctx := context.WithoutCancel(c.ctx)
	f := run.Followup
	h, err := c.muxAIHistory()
	if err != nil {
		return
	}
	// While Background AI is Off the claim has already moved the follow-up on; nothing runs and
	// the skip is a quiet card (mux-ai.md "Running").
	if c.muxAIBackground(ctx).Mode == muxrules.ModeOff {
		c.postMuxAIFollowupOff(ctx, h, f)
		return
	}
	due := muxai.Item{ID: "fud_" + newMuxAIRandom(), Kind: muxai.KindCard, Trust: muxai.TrustHostCard,
		Text: fmt.Sprintf("Scheduled follow-up: %q", f.Instruction)}
	if run.Late {
		due.Text += "\n" + muxfollowup.LateLabel(run)
	}
	due.Result, _ = json.Marshal(map[string]any{"card": "followup_due", "followup_id": f.ID,
		"scheduled_ts": run.Scheduled.UnixMilli(), "ran_ts": run.RanAt.UnixMilli(), "late": run.Late})
	_ = h.Append(ctx, due)

	skip := func(reason string) {
		card := muxai.Item{ID: "fus_" + newMuxAIRandom(), Kind: muxai.KindCard, Trust: muxai.TrustHostCard,
			Text: fmt.Sprintf("Scheduled follow-up skipped: %s. %q", reason, f.Instruction)}
		card.Result, _ = json.Marshal(map[string]any{"card": "followup_skipped", "followup_id": f.ID})
		_ = h.AppendNotify(ctx, card)
	}
	prov, provider, model, err := c.muxAISelected()
	if err != nil {
		skip("no mux assistant account is ready")
		return
	}
	if c.muxAIProviderHealth(ctx, prov.ID) != muxrules.HealthOK {
		skip("the mux assistant account needs you to sign in again")
		return
	}
	rules, err := c.muxAIRules()
	if err != nil {
		skip("the background budget is unavailable")
		return
	}
	bg := rules.Background(ctx)
	res, err := rules.ReserveRun(ctx, "followup", f.ID, prov.ID)
	if err != nil {
		skip("the background budget is unavailable")
		return
	}
	switch res.Reason {
	case "":
	case muxrules.ReasonOff:
		c.postMuxAIFollowupOff(ctx, h, f)
		return
	case "followup_daily_runs":
		skip(fmt.Sprintf("it already ran %d times today", bg.Limits.DailyRuns))
		return
	default:
		skip("the account's daily background budget is used up")
		return
	}
	// Stopping Core stops the turn; the cards are still written.
	out := c.runMuxAIFollowupTurn(c.ctx, f, prov.ID, provider, model, res.Run)
	_ = rules.SettleRun(ctx, res, out.tokens)
	c.postMuxAIFollowupResult(ctx, h, f, prov.ID, out)
}

// postMuxAIFollowupOff posts the quiet card for a follow-up that came due while Background AI is
// Off. It does not notify.
func (c *Core) postMuxAIFollowupOff(ctx context.Context, h *muxai.History, f muxfollowup.Followup) {
	card := muxai.Item{ID: "fus_" + newMuxAIRandom(), Kind: muxai.KindCard, Trust: muxai.TrustHostCard,
		Text: fmt.Sprintf("Skipped: background AI is off. Scheduled follow-up: %q", f.Instruction)}
	card.Result, _ = json.Marshal(map[string]any{"card": "followup_skipped", "followup_id": f.ID, "reason": muxrules.ReasonOff})
	_ = h.Append(ctx, card)
}

// followupTurn is what a follow-up's turn produced.
type followupTurn struct {
	status   muxai.Status
	err      error
	text     string
	provider string
	model    string
	tokens   int
	wanted   []string
}

// runMuxAIFollowupTurn runs the background turn: the stored instruction is its only instruction,
// and its intent scope comes from that text alone; the context IDs are host data; Mux tools are
// reads and changes the user set to Allow, never device tools; run is the Background AI setting's
// per-run bounds.
func (c *Core) runMuxAIFollowupTurn(ctx context.Context, f muxfollowup.Followup, account string, provider muxai.Provider,
	model string, run muxrules.RunBounds) followupTurn {
	turnID := "fu_" + newMuxAIRandom()
	intent := muxai.DeriveIntent(f.Instruction)
	// mux sends by itself only when the stored words ask it to send or reply, not to remind the
	// user to (mux-ai.md "Running").
	if !muxai.AsksToSend(f.Instruction) {
		intent = intent.WithoutSends()
	}
	h, err := c.muxAIHistory()
	if err != nil {
		return followupTurn{status: muxai.StatusFailed, err: err}
	}
	b := c.muxAIBroker()
	bp, err := b.Open(toolbroker.Session{Source: toolbroker.SourceMuxAIBackground, ID: turnID,
		Grant: toolbroker.Grant{Profiles: []string{f.Profile}, AllAccounts: true,
			Scopes: append(slices.Clone(toolbroker.ReadScopes), toolbroker.ActionScopes...),
			Policy: c.BackgroundApprovalPolicy()}})
	if err != nil {
		return followupTurn{status: muxai.StatusFailed, err: err}
	}
	defer b.Close(bp)
	if err := b.SetIntent(bp, intent.BrokerScopes()); err != nil {
		return followupTurn{status: muxai.StatusFailed, err: err}
	}
	sess := &muxAIMemSession{}
	ctxData, _ := json.Marshal(map[string]any{"followup_id": f.ID, "context": f.Context,
		"scheduled_for_local": f.Local, "zone": f.Zone, "now": c.now().In(c.muxAIZone()).Format(time.RFC3339)})
	sess.items = []muxai.Item{
		{ID: "fuc_" + turnID, Kind: muxai.KindCard, Trust: muxai.TrustHostCard, Text: "scheduled follow-up", Result: ctxData},
		// The user's own words, saved from their message when they asked (muxfollowup.BindInstruction).
		{ID: "u_" + turnID, Kind: muxai.KindUser, Trust: muxai.TrustUserInstruction, Text: f.Instruction},
	}
	tap := &muxfollowup.TapRegistry{}
	sendLog := &bgSendLog{c: c, h: h, source: "followup", sourceID: f.ID,
		inner: &muxai.BrokerRegistry{Broker: b, Principal: bp, Intent: intent.BrokerScopes(), Profile: f.Profile, Zone: c.muxAIZone}}
	turn := &muxai.Turn{
		Principal: muxai.Principal{Profile: f.Profile, Account: account, TurnID: turnID, Epoch: 1, Background: true, Intent: intent},
		Provider:  provider, Model: model, Instructions: muxAIFollowupInstructions,
		Registries: muxai.Registries{sendLog, tap},
		Session:    sess, MaxCalls: run.Calls, MaxTokens: run.Tokens, Now: c.now, Zone: c.muxAIZone,
	}
	tctx, cancel := context.WithTimeout(ctx, run.Timeout)
	defer cancel()
	res := turn.Run(tctx)
	out := followupTurn{status: res.Status, err: res.Err, provider: res.Provider, model: res.Model,
		tokens: res.Usage.InputTokens + res.Usage.OutputTokens}
	for _, a := range tap.Wanted() {
		// A send the log already reported needs no second note.
		if (a == "send_message" || a == "send_email") && sendLog.Logged() > 0 {
			continue
		}
		out.wanted = append(out.wanted, a)
	}
	if res.Status == muxai.StatusCancelled && errors.Is(tctx.Err(), context.DeadlineExceeded) {
		out.status, out.err = muxai.StatusCapped, fmt.Errorf("the run reached its %d-minute limit", run.Minutes)
	}
	items, _ := sess.Items(context.WithoutCancel(ctx))
	for _, it := range items {
		switch {
		case it.Kind == muxai.KindAssistant:
			out.text = it.Text
		case it.Kind == muxai.KindToolResult && it.IsError && it.Tool != muxfollowup.ToolNeedsTap && !bgSendTools[it.Tool]:
			// A change the broker refused (a send's outcome has its own card from the send log) for want of a card (a network that always needs a tap).
			var r struct {
				Status string `json:"status"`
			}
			if json.Unmarshal(it.Result, &r) == nil && (r.Status == "approval_required" || r.Status == "not_permitted") &&
				!slices.Contains(out.wanted, "other_change") {
				out.wanted = append(out.wanted, "other_change")
			}
		}
	}
	return out
}

// postMuxAIFollowupResult posts the run's reply as a follow-up result card, which notifies, and a
// plain card for each action that needs the user's tap.
func (c *Core) postMuxAIFollowupResult(ctx context.Context, h *muxai.History, f muxfollowup.Followup, account string, out followupTurn) {
	if out.text != "" {
		card := muxai.Item{ID: "fur_" + newMuxAIRandom(), Kind: muxai.KindCard, Trust: muxai.TrustModelOutput,
			Text: out.text, Provider: out.provider, Model: out.model, ModelWithheld: out.model == "", AccountID: account}
		card.Result, _ = json.Marshal(map[string]any{"card": "followup_run", "followup_id": f.ID, "status": out.status})
		_ = h.AppendNotify(ctx, card)
	}
	for _, a := range out.wanted {
		note := muxai.Item{ID: "fut_" + newMuxAIRandom(), Kind: muxai.KindCard, Trust: muxai.TrustHostCard,
			Text: muxfollowup.TapCardText(a)}
		note.Result, _ = json.Marshal(map[string]any{"card": "needs_tap", "followup_id": f.ID, "action": a})
		if out.text == "" {
			_ = h.AppendNotify(ctx, note)
			out.text = note.Text
			continue
		}
		_ = h.Append(ctx, note)
	}
	if out.status != muxai.StatusCompleted && out.text == "" {
		card := muxAIErrorCard(out.err)
		card.Text = "Scheduled follow-up did not finish. " + card.Text
		_ = h.AppendNotify(ctx, card)
	}
	c.publish(map[string]any{"type": "muxai.turn", "conversation_id": h.ConvID, "status": out.status,
		"provider": out.provider, "model": out.model, "background": true})
}

// handleMuxAIFollowups answers the muxai.followups.* methods (core-api.md "Scheduled follow-ups").
func (c *Core) handleMuxAIFollowups(method string, raw json.RawMessage) (any, error) {
	p, err := parse[struct {
		ID          string  `json:"id"`
		ProfileID   string  `json:"profile_id"`
		Instruction *string `json:"instruction"`
		Date        string  `json:"date"`
		Time        string  `json:"time"`
	}](raw)
	if err != nil {
		return nil, err
	}
	svc, err := c.muxAIFollowups()
	if err != nil {
		return nil, err
	}
	if p.ProfileID == "" {
		p.ProfileID = store.EverythingProfile
	}
	fail := func(err error) error {
		var ve *muxfollowup.ValidationError
		if errors.As(err, &ve) {
			return errors.New(ve.Msg)
		}
		return err
	}
	switch method {
	case "muxai.followups.list":
		list, err := svc.List(c.ctx, p.ProfileID)
		if err != nil {
			return nil, err
		}
		views := make([]muxfollowup.View, 0, len(list))
		for _, f := range list {
			views = append(views, muxfollowup.ViewOf(f))
		}
		zone, now := svc.NowLocal()
		return map[string]any{"followups": views, "zone": zone, "now_local": now}, nil
	case "muxai.followups.edit":
		f, err := svc.EditFromProfile(c.ctx, p.ProfileID, p.ID, muxfollowup.Edit{Instruction: p.Instruction,
			When: muxfollowup.When{Date: p.Date, Time: p.Time}})
		if err != nil {
			return nil, fail(err)
		}
		return muxfollowup.ViewOf(f), nil
	case "muxai.followups.cancel":
		f, err := svc.Cancel(c.ctx, p.ProfileID, p.ID)
		if err != nil {
			return nil, fail(err)
		}
		return muxfollowup.ViewOf(f), nil
	}
	return nil, fmt.Errorf("unknown method %s", method)
}
