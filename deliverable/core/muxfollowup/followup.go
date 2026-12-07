package muxfollowup

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits (mux-ai.md "Limits and storage").
const (
	// MaxActive is the most active follow-ups on the device, across profiles.
	MaxActive = 50
	// MaxInstruction is the longest instruction, in characters.
	MaxInstruction = 1000
	// MaxAhead is how far ahead the first run may be.
	MaxAhead = 366 * 24 * time.Hour
	// LateAfter is how late a run must start to be labelled late.
	LateAfter = time.Minute
	// Retention is how long done and cancelled follow-ups are kept.
	Retention = 7 * 24 * time.Hour
)

// State is a follow-up's state.
type State string

const (
	StateActive    State = "active"
	StateDone      State = "done"
	StateCancelled State = "cancelled"
)

// Context names what the instruction refers to by ID only, never by content.
type Context struct {
	ConversationIDs []string `json:"conversation_ids,omitempty"`
	ItemIDs         []string `json:"item_ids,omitempty"`
	ThreadIDs       []string `json:"thread_ids,omitempty"`
}

func (c Context) empty() bool {
	return len(c.ConversationIDs) == 0 && len(c.ItemIDs) == 0 && len(c.ThreadIDs) == 0
}

// maxRefs bounds each context list, and maxRefLen each ID.
const (
	maxRefs   = 20
	maxRefLen = 200
)

func (c Context) validate() error {
	for _, l := range [][]string{c.ConversationIDs, c.ItemIDs, c.ThreadIDs} {
		if len(l) > maxRefs {
			return invalid("context: at most %d IDs of each kind", maxRefs)
		}
		for _, id := range l {
			if id == "" || len(id) > maxRefLen || strings.ContainsFunc(id, unicode.IsSpace) {
				return invalid("context holds IDs only")
			}
		}
	}
	return nil
}

// Followup is one scheduled follow-up.
type Followup struct {
	ID      string `json:"id"`
	Profile string `json:"profile_id"`
	// Instruction is an excerpt of the user's own message, in their own characters.
	Instruction string `json:"instruction"`
	// DueTS is the next run, Unix milliseconds.
	DueTS int64 `json:"due_ts"`
	// Zone is the IANA zone the follow-up was saved in; wall times are kept there.
	Zone string `json:"zone"`
	// Local is the wall time the user asked for, in Zone.
	Local       string  `json:"local"`
	Anchor      Anchor  `json:"anchor"`
	Repeat      *Repeat `json:"repeat,omitempty"`
	Context     Context `json:"context"`
	CreatedTurn string  `json:"-"`
	CreatedTS   int64   `json:"created_ts"`
	UpdatedTS   int64   `json:"updated_ts"`
	LastRunTS   int64   `json:"last_run_ts"`
	Runs        int     `json:"runs"`
	State       State   `json:"state"`
}

// View is a follow-up as lists show it: NextLocal is the next run's wall time in its zone.
type View struct {
	Followup
	NextLocal string `json:"next_local"`
	When      string `json:"when"`
	RRULE     string `json:"rrule,omitempty"`
}

// ViewOf describes f for lists, cards and tool results.
func ViewOf(f Followup) View {
	v := View{Followup: f, When: Describe(f)}
	if loc, err := time.LoadLocation(f.Zone); err == nil {
		v.NextLocal = time.UnixMilli(f.DueTS).In(loc).Format(WallLayout)
	}
	if f.Repeat != nil {
		v.RRULE = f.Repeat.RRULE()
	}
	return v
}

// When is a requested time: exactly one of InMinutes, Time (with an optional Date), or Repeat
// (with Time for its time of day unless it names its own).
type When struct {
	InMinutes *int    `json:"in_minutes,omitempty"`
	Date      string  `json:"date,omitempty"`
	Time      string  `json:"time,omitempty"`
	Repeat    *Repeat `json:"repeat,omitempty"`
}

func (w When) empty() bool {
	return w.InMinutes == nil && w.Date == "" && w.Time == "" && w.Repeat == nil
}

// Request is a follow-up as the model asks for it.
type Request struct {
	Instruction string   `json:"instruction,omitempty"`
	Context     *Context `json:"context,omitempty"`
	When
}

// ValidationError is a request the user or the model can fix; Msg says how.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func invalid(format string, a ...any) error { return &ValidationError{Msg: fmt.Sprintf(format, a...)} }

var errTooMany = invalid("There are already %d active follow-ups. Cancel one first.", MaxActive)

// ErrNotUserWords is an instruction that is not an excerpt of the user's message.
var ErrNotUserWords = invalid("The instruction must quote your message: pass an exact excerpt of what you typed, or leave it out to use the whole message.")

// ErrNoScheduleAsked is a schedule call from a message that asks for no later or repeated run.
var ErrNoScheduleAsked = invalid("Your message did not ask for a later or repeated run, so nothing was scheduled.")

// Event is a change the host shows as a card and publishes.
type Event struct {
	Kind     string // created, edited, cancelled
	Followup Followup
}

// Options configure a Service. DB is required.
type Options struct {
	DB  *sql.DB
	Now func() time.Time
	// Zone is the device's IANA time zone for new follow-ups; nil or empty is UTC.
	Zone func() string
	// Changed is told of every save, edit and cancel, after the write.
	Changed func(ctx context.Context, ev Event)
}

// Service keeps follow-ups.
type Service struct {
	o     Options
	store *sqlStore
}

// New returns a service.
func New(o Options) (*Service, error) {
	if o.DB == nil {
		return nil, errors.New("muxfollowup: DB is required")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Service{o: o, store: &sqlStore{db: o.DB}}, nil
}

// Zone is the device zone new follow-ups are saved in, and its location.
func (s *Service) Zone() (string, *time.Location) {
	name := ""
	if s.o.Zone != nil {
		name = s.o.Zone()
	}
	if loc, err := time.LoadLocation(name); err == nil && name != "" && name != "Local" {
		return name, loc
	}
	return "UTC", time.UTC
}

// NowLocal is the device's zone and its local time now, for lists.
func (s *Service) NowLocal() (zone, now string) {
	zone, loc := s.Zone()
	return zone, s.o.Now().In(loc).Format(WallLayout)
}

func newID() string {
	b := make([]byte, 9)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "fu_" + hex.EncodeToString(b)
}

// scheduleCue is a message asking for a later or repeated run (mux-ai.md "The user's own words").
var scheduleCue = regexp.MustCompile(`(?i)\b(remind|later|again|follow[- ]?up|schedul\w*|tomorrow|tonight|every|each|daily|weekly|weekdays?|weekends?|(mon|tues|wednes|thurs|fri|satur|sun)days?|noon|midnight|o'clock|next (week|month|morning|evening))\b|\bin (an?|\d+|a few|a couple of|half an) ?(m|min|mins|minutes?|h|hr|hrs|hours?|days?|weeks?)\b|\bat \d{1,2}\b|\b\d{1,2}:\d{2}\b|\b\d{1,2} ?(am|pm)\b`)

// AsksForSchedule reports whether the user's message asks for a later or repeated run.
func AsksForSchedule(userText string) bool { return scheduleCue.MatchString(userText) }

// BindInstruction returns the instruction to store for a requested one: an exact excerpt of the
// user's message, in the user's own characters. Whitespace runs count as one space and letter
// case may differ; surrounding quotes the model added are ignored. An empty request stores the
// whole message. Anything else is ErrNotUserWords, so the model can never write the instruction.
func BindInstruction(userText, requested string) (string, error) {
	user := []rune(strings.Join(strings.Fields(userText), " "))
	req := []rune(strings.Join(strings.Fields(strings.Trim(strings.TrimSpace(requested), "\"'“”‘’`")), " "))
	var out string
	if len(req) == 0 {
		out = string(user)
	} else {
		at := indexFold(user, req)
		if at < 0 {
			return "", ErrNotUserWords
		}
		out = string(user[at : at+len(req)])
	}
	if strings.TrimSpace(out) == "" {
		return "", invalid("The instruction is empty.")
	}
	if utf8.RuneCountInString(out) > MaxInstruction {
		return "", invalid("The instruction is longer than %d characters.", MaxInstruction)
	}
	return out, nil
}

// indexFold is the first rune index of needle in hay, comparing with Unicode case folding.
func indexFold(hay, needle []rune) int {
	for i := 0; i+len(needle) <= len(hay); i++ {
		ok := true
		for j, r := range needle {
			if !equalFold(hay[i+j], r) {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return -1
}

func equalFold(a, b rune) bool {
	if a == b {
		return true
	}
	return strings.EqualFold(string(a), string(b))
}

// checkText checks an instruction typed in the profile's edit form.
func checkText(text string) (string, error) {
	t := strings.TrimSpace(text)
	if t == "" {
		return "", invalid("The instruction is empty.")
	}
	if utf8.RuneCountInString(t) > MaxInstruction {
		return "", invalid("The instruction is longer than %d characters.", MaxInstruction)
	}
	return t, nil
}

// timing is a resolved schedule.
type timing struct {
	due    time.Time
	local  string
	anchor Anchor
	repeat *Repeat
}

// parseDate reads today, tomorrow or YYYY-MM-DD in loc at now.
func parseDate(s string, now time.Time, loc *time.Location) (y int, m time.Month, d int, err error) {
	local := now.In(loc)
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "today":
		return local.Year(), local.Month(), local.Day(), nil
	case "tomorrow":
		t := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, time.UTC)
		return t.Year(), t.Month(), t.Day(), nil
	}
	t, perr := time.Parse(time.DateOnly, strings.TrimSpace(s))
	if perr != nil {
		return 0, 0, 0, invalid("date must be today, tomorrow or YYYY-MM-DD")
	}
	return t.Year(), t.Month(), t.Day(), nil
}

// resolve turns a requested time into the next run, in loc at now.
func resolve(w When, now time.Time, loc *time.Location) (timing, error) {
	n := 0
	if w.InMinutes != nil {
		n++
	}
	if w.Repeat != nil {
		n++
	} else if w.Time != "" || w.Date != "" {
		n++
	}
	if n != 1 {
		return timing{}, invalid("give exactly one of in_minutes, time (with an optional date) or repeat")
	}
	var t timing
	switch {
	case w.InMinutes != nil:
		m := *w.InMinutes
		if m < 1 {
			return timing{}, invalid("in_minutes must be at least 1")
		}
		if time.Duration(m)*time.Minute > MaxAhead {
			return timing{}, invalid("a follow-up must run within a year")
		}
		t.due = now.Add(time.Duration(m) * time.Minute).Truncate(time.Second)
		t.local, t.anchor = t.due.In(loc).Format(WallLayout), AnchorInstant
	case w.Repeat != nil:
		r := *w.Repeat
		r.ByDay, r.ByHour, r.ByMinute = append([]string(nil), r.ByDay...), append([]int(nil), r.ByHour...), append([]int(nil), r.ByMinute...)
		if w.Time != "" {
			if len(r.ByHour) > 0 {
				return timing{}, invalid("give time or repeat.by_hour, not both")
			}
			h, m, err := ParseClock(w.Time)
			if err != nil {
				return timing{}, err
			}
			r.ByHour, r.ByMinute = []int{h}, []int{m}
		}
		r.Normalize()
		if err := r.Validate(); err != nil {
			return timing{}, err
		}
		after := now
		if w.Date != "" {
			y, mo, d, err := parseDate(w.Date, now, loc)
			if err != nil {
				return timing{}, err
			}
			if start := ResolveWall(y, mo, d, 0, 0, loc).Add(-time.Millisecond); start.After(after) {
				after = start
			}
		}
		t.due = r.Next(after, loc)
		if t.due.IsZero() {
			return timing{}, invalid("the recurrence has no run left before its until date")
		}
		t.local, t.anchor, t.repeat = t.due.In(loc).Format(WallLayout), AnchorWall, &r
	default:
		if w.Time == "" {
			return timing{}, invalid("give a time (HH:MM) with the date")
		}
		h, m, err := ParseClock(w.Time)
		if err != nil {
			return timing{}, err
		}
		date := w.Date
		if date == "" {
			date = "today"
		}
		y, mo, d, err := parseDate(date, now, loc)
		if err != nil {
			return timing{}, err
		}
		t.due = ResolveWall(y, mo, d, h, m, loc)
		if !t.due.After(now) {
			if w.Date != "" {
				return timing{}, invalid("that time has already passed")
			}
			// No date: the next time that clock time comes.
			next := time.Date(y, mo, d+1, 0, 0, 0, 0, time.UTC)
			y, mo, d = next.Year(), next.Month(), next.Day()
			t.due = ResolveWall(y, mo, d, h, m, loc)
		}
		t.local = fmt.Sprintf("%04d-%02d-%02dT%02d:%02d", y, mo, d, h, m)
		t.anchor = AnchorWall
	}
	if t.due.Sub(now) > MaxAhead {
		return timing{}, invalid("a follow-up must run within a year")
	}
	return t, nil
}

// Create saves a follow-up the user asked for in their message userText, during turnID.
func (s *Service) Create(ctx context.Context, profile, turnID, userText string, req Request) (Followup, error) {
	if profile == "" {
		return Followup{}, invalid("profile is required")
	}
	if !AsksForSchedule(userText) {
		return Followup{}, ErrNoScheduleAsked
	}
	instruction, err := BindInstruction(userText, req.Instruction)
	if err != nil {
		return Followup{}, err
	}
	var refs Context
	if req.Context != nil {
		refs = *req.Context
		if err := refs.validate(); err != nil {
			return Followup{}, err
		}
	}
	now := s.o.Now()
	zone, loc := s.Zone()
	t, err := resolve(req.When, now, loc)
	if err != nil {
		return Followup{}, err
	}
	f := Followup{ID: newID(), Profile: profile, Instruction: instruction, DueTS: t.due.UnixMilli(), Zone: zone,
		Local: t.local, Anchor: t.anchor, Repeat: t.repeat, Context: refs, CreatedTurn: turnID,
		CreatedTS: now.UnixMilli(), UpdatedTS: now.UnixMilli(), State: StateActive}
	if err := s.store.insert(ctx, f, MaxActive); err != nil {
		return Followup{}, err
	}
	s.changed(ctx, "created", f)
	return f, nil
}

func (s *Service) changed(ctx context.Context, kind string, f Followup) {
	if s.o.Changed != nil {
		s.o.Changed(context.WithoutCancel(ctx), Event{Kind: kind, Followup: f})
	}
}

// Get returns a follow-up of profile.
func (s *Service) Get(ctx context.Context, profile, id string) (Followup, error) {
	f, err := s.store.get(ctx, id)
	if err != nil {
		return Followup{}, err
	}
	if f.Profile != profile {
		return Followup{}, ErrNotFound
	}
	return f, nil
}

// List returns profile's active follow-ups by next run.
func (s *Service) List(ctx context.Context, profile string) ([]Followup, error) {
	return s.store.query(ctx, `profile = ? AND state = ? ORDER BY due_ts, id`, profile, StateActive)
}

// Edit is a change to a follow-up. A nil Instruction keeps the text; an empty When keeps the time.
type Edit struct {
	Instruction *string
	When        When
}

// EditFromChat applies an edit the user asked for in their message userText: a new instruction
// must be an excerpt of it, like a new follow-up's.
func (s *Service) EditFromChat(ctx context.Context, profile, id, userText string, e Edit) (Followup, error) {
	if e.Instruction != nil {
		text, err := BindInstruction(userText, *e.Instruction)
		if err != nil {
			return Followup{}, err
		}
		e.Instruction = &text
	}
	return s.edit(ctx, profile, id, e)
}

// EditFromProfile applies the user's edit from the mux profile's Scheduled section: the text is
// what they typed there.
func (s *Service) EditFromProfile(ctx context.Context, profile, id string, e Edit) (Followup, error) {
	if e.Instruction != nil {
		text, err := checkText(*e.Instruction)
		if err != nil {
			return Followup{}, err
		}
		e.Instruction = &text
	}
	return s.edit(ctx, profile, id, e)
}

func (s *Service) edit(ctx context.Context, profile, id string, e Edit) (Followup, error) {
	cur, err := s.Get(ctx, profile, id)
	if err != nil {
		return Followup{}, err
	}
	if cur.State != StateActive {
		return Followup{}, invalid("This follow-up is %s.", cur.State)
	}
	next := cur
	if e.Instruction != nil {
		next.Instruction = *e.Instruction
	}
	if !e.When.empty() {
		// An edit keeps the follow-up's zone (mux-ai.md "Times, time zones and daylight saving").
		loc, err := time.LoadLocation(cur.Zone)
		if err != nil {
			return Followup{}, err
		}
		w := e.When
		now := s.o.Now()
		if cur.Repeat != nil && w.Repeat == nil {
			if w.Date != "" || w.InMinutes != nil {
				return Followup{}, invalid("a recurring follow-up has no date; change its repeat, or cancel it and schedule a new one")
			}
			// A new time of day for the same days.
			r := *cur.Repeat
			r.ByHour, r.ByMinute = nil, nil
			w.Repeat = &r
		}
		t, err := resolve(w, now, loc)
		if err != nil {
			return Followup{}, err
		}
		next.DueTS, next.Local, next.Anchor, next.Repeat = t.due.UnixMilli(), t.local, t.anchor, t.repeat
		if e.When.Repeat != nil {
			next.Runs = 0
		}
	}
	next.UpdatedTS = s.o.Now().UnixMilli()
	if err := s.store.update(ctx, next, cur.DueTS, cur.Runs); err != nil {
		return Followup{}, err
	}
	s.changed(ctx, "edited", next)
	return next, nil
}

// Cancel cancels an active follow-up of profile.
func (s *Service) Cancel(ctx context.Context, profile, id string) (Followup, error) {
	cur, err := s.Get(ctx, profile, id)
	if err != nil {
		return Followup{}, err
	}
	if cur.State != StateActive {
		return Followup{}, invalid("This follow-up is %s.", cur.State)
	}
	next := cur
	next.State, next.UpdatedTS = StateCancelled, s.o.Now().UnixMilli()
	if err := s.store.update(ctx, next, cur.DueTS, cur.Runs); err != nil {
		return Followup{}, err
	}
	s.changed(ctx, "cancelled", next)
	return next, nil
}

// NextDue is the earliest active follow-up's due time, 0 for none.
func (s *Service) NextDue(ctx context.Context) (int64, error) { return s.store.nextDue(ctx) }

// Run is one claimed run: the follow-up as it was due, when it was due, when it ran, and the
// follow-up after the claim (its next occurrence, or done).
type Run struct {
	Followup  Followup
	Scheduled time.Time
	RanAt     time.Time
	Late      bool
	After     Followup
}

// Claim takes every due follow-up for one run each. In one write per follow-up it moves a
// recurring one to its first occurrence after now, so missed occurrences are never replayed, or
// marks it done; a one-time follow-up is done. A run is claimed at most once, even when the alarm
// and the timer fire together, and is never retried.
func (s *Service) Claim(ctx context.Context) ([]Run, error) {
	now := s.o.Now()
	due, err := s.store.query(ctx, `state = ? AND due_ts <= ? ORDER BY due_ts, id`, StateActive, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	var out []Run
	for _, f := range due {
		after := f
		after.Runs++
		after.LastRunTS, after.UpdatedTS = now.UnixMilli(), now.UnixMilli()
		after.State = StateDone
		if f.Repeat != nil && (f.Repeat.Count == 0 || after.Runs < f.Repeat.Count) {
			if loc, err := time.LoadLocation(f.Zone); err == nil {
				if next := f.Repeat.Next(now, loc); !next.IsZero() {
					after.DueTS, after.State = next.UnixMilli(), StateActive
				}
			}
		}
		if err := s.store.update(ctx, after, f.DueTS, f.Runs); errors.Is(err, ErrConflict) {
			continue // another wake-up claimed it, or the user changed it
		} else if err != nil {
			return out, err
		}
		sched := time.UnixMilli(f.DueTS)
		out = append(out, Run{Followup: f, Scheduled: sched, RanAt: now, Late: now.Sub(sched) > LateAfter, After: after})
	}
	return out, nil
}

// Prune deletes done and cancelled follow-ups older than Retention.
func (s *Service) Prune(ctx context.Context) error {
	return s.store.prune(ctx, s.o.Now().Add(-Retention).UnixMilli())
}

// LateLabel is the due card's late line: "Scheduled for 09:00, ran at 09:42", with dates when the
// run is on another day. Times are in the follow-up's zone.
func LateLabel(r Run) string {
	loc, err := time.LoadLocation(r.Followup.Zone)
	if err != nil {
		loc = time.UTC
	}
	s, a := r.Scheduled.In(loc), r.RanAt.In(loc)
	layout := "15:04"
	if s.Format(time.DateOnly) != a.Format(time.DateOnly) {
		layout = "Mon, Jan 2 15:04"
	}
	return fmt.Sprintf("Scheduled for %s, ran at %s", s.Format(layout), a.Format(layout))
}
