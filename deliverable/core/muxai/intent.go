package muxai

import (
	"regexp"
	"slices"
	"strings"

	"most/core/toolbroker"
)

// IntentScope is the set of action families a user's composer submit asked for. The host derives
// it from the trusted instruction text alone, before any model call; model output, tool data and
// compaction entries never add to it. A prompt with no action words is read-only: no draft or
// write tool is offered, and none is invoked if the model asks for one anyway.
type IntentScope struct {
	Actions map[string]bool
	// Denied are exact actions taken out of a family the words allow (WithoutSends).
	Denied map[string]bool
}

// Action families. A tool's Action ("chat.send") matches its family prefix ("chat") or the exact
// action.
const (
	IntentDraft    = "drafts"
	IntentChat     = "chat"
	IntentEmail    = "email"
	IntentCalendar = "calendar"
	IntentRule     = "rule"
)

var intentWords = []struct {
	family string
	re     *regexp.Regexp
}{
	{IntentDraft, regexp.MustCompile(`\b(draft|compose|write (a|an|the|my)? ?(reply|message|email|note|response)|prepare (a|an)? ?(reply|response|message|email))\b`)},
	{IntentChat, regexp.MustCompile(`\b(send|reply|respond|forward|react|archive|remind me)\b`)},
	{IntentEmail, regexp.MustCompile(`\b(send|reply|respond|forward)\b`)},
	{IntentCalendar, regexp.MustCompile(`\b(schedule|book|reschedule|invite|add (it|this|that|an event|a meeting) to (my )?calendar|create (an |a )?(event|meeting))\b`)},
	{IntentRule, regexp.MustCompile(`\b(whenever|every time|each time|from now on|(create|make|add|set up|change|edit|update|pause|delete|remove) (a |an |my |the |that )?rules?|notify me|alert me|group (my )?notifications|when [^?]* (arrives|comes in|emails me|messages me|writes))\b`)},
}

// deviceWords map the user's own words to the one phone capability they ask for
// (phone-tools.md "Consent"). Each match adds only that capability's scope: asking to read
// something aloud never lets the model read the location, the clipboard, photos or contacts.
var deviceWords = []struct {
	scope string
	re    *regexp.Regexp
}{
	{"phone.tts", regexp.MustCompile(`\b(aloud|out loud|speak (it|this|that|them)|speak (the|this|that|my|your) [a-z]+|read (it|this|that|them|the [a-z]+) (to me|out)|read (it|this|that|them) for me|read (me|to me) (the|this|that|your|my) [a-z]+)\b`)},
	{"phone.flashlight", regexp.MustCompile(`\b(flashlight|torch)\b`)},
	{"phone.alarm", regexp.MustCompile(`\b(alarm|timer|open (the )?clock|clock app)\b`)},
	// Capture and private reads need a verb: a bare noun ("the camera", "my location") can be the
	// subject of a question about content, and under Allow the words are the whole gate.
	{"phone.location", regexp.MustCompile(`\b(where am i|where i am|what'?s my (current |exact )?location|(share|send|get|find|tell me) my (current |exact )?location|my current location)\b`)},
	{"phone.clipboard", regexp.MustCompile(`\b((what'?s|what is|read|check|show|get) (in |on )?(my |the )?clipboard|from (my |the )?clipboard|paste (it|what i copied)|copy (it|this|that) to (my |the )?clipboard)\b`)},
	{"phone.camera", regexp.MustCompile(`\b((take|snap) (a |my )?(photo|picture|selfie)|open (the )?camera)\b`)},
	{"phone.photo", regexp.MustCompile(`\b((pick|choose|select) (a |some |my |the )?(photos?|pictures?|images?)|from my gallery)\b`)},
	{"phone.contacts", regexp.MustCompile(`\b(pick|choose|select) (a |one )?contact\b`)},
	{"phone.battery", regexp.MustCompile(`\bbattery\b`)},
	{"phone.network", regexp.MustCompile(`\b(network|wi-?fi|mobile data|am i online|internet connection)\b`)},
	{"phone.device", regexp.MustCompile(`\b(android version|os version|which (phone|device)|app version)\b`)},
	{"phone.notifications", regexp.MustCompile(`\bnotifications? (are |is )?(on|off|enabled|allowed|blocked)\b`)},
	{"phone.sensors", regexp.MustCompile(`\b(accelerometer|gyroscope|light sensor|light level|sensors?)\b`)},
}

// ScopeFeedbackSend is the action scope of mux.send_feedback (login-and-health.md "From the mux
// assistant"). MCP clients are never granted it.
const ScopeFeedbackSend toolbroker.Scope = "feedback.send"

// feedbackWords ask to send a feedback report. They need a verb: a bare "feedback" or "bug
// report" can be the subject of a question ("give me feedback on this draft", "summarize Bob's bug
// report").
var feedbackWords = []struct {
	scope toolbroker.Scope
	re    *regexp.Regexp
}{
	{ScopeFeedbackSend, regexp.MustCompile(`\b(send (my |some |a |this |the )?(feedback|bug report)|(report|file) (a |an |this |the )?(bug|problem|issue)|send (the |my )?logs)\b`)},
}

// DeriveIntent reads action families from one trusted composer submit. Replies and sends also
// allow drafts, because the default outcome of a reply request is a draft the user sends.
func DeriveIntent(instruction string) IntentScope {
	text := strings.ToLower(instruction)
	s := IntentScope{Actions: map[string]bool{}}
	for _, w := range intentWords {
		if w.re.MatchString(text) {
			s.Actions[w.family] = true
		}
	}
	for _, w := range deviceWords {
		if w.re.MatchString(text) {
			s.Actions[w.scope] = true
		}
	}
	for _, w := range feedbackWords {
		if w.re.MatchString(text) {
			s.Actions[string(w.scope)] = true
		}
	}
	if s.Actions[IntentChat] || s.Actions[IntentEmail] {
		s.Actions[IntentDraft] = true
	}
	return s
}

// Allows reports whether an action ("chat.send", "drafts.write", "rule.create") is in scope.
func (s IntentScope) Allows(action string) bool {
	if action == "" || s.Actions == nil || s.Denied[action] {
		return false
	}
	family, rest, _ := strings.Cut(action, ".")
	if family == "mac" {
		// Mac device tools register under phone.*; no mac.* action is ever allowed.
		return false
	}
	if family == "phone" {
		// A device tool ("phone.tts.speak") or scope ("phone.tts") is allowed only by its own
		// capability, never by another device word.
		capability, _, _ := strings.Cut(rest, ".")
		return s.Actions["phone."+capability]
	}
	if s.Actions[action] {
		return true
	}
	return s.Actions[family]
}

// DeviceScopes returns the phone capabilities the user's words asked for, for
// toolbroker.SetIntent.
func (s IntentScope) DeviceScopes() []toolbroker.Scope {
	var out []toolbroker.Scope
	for _, w := range deviceWords {
		if s.Actions[w.scope] {
			out = append(out, toolbroker.Scope(w.scope))
		}
	}
	return out
}

// FeedbackScopes returns the feedback scope when the user's words asked to send feedback, for
// toolbroker.SetIntent.
func (s IntentScope) FeedbackScopes() []toolbroker.Scope {
	var out []toolbroker.Scope
	for _, w := range feedbackWords {
		if s.Actions[string(w.scope)] {
			out = append(out, w.scope)
		}
	}
	return out
}

// Empty reports a read-only turn.
func (s IntentScope) Empty() bool { return len(s.Actions) == 0 }

// BrokerScopes maps the intent to the broker's action scopes, for toolbroker.SetIntent.
func (s IntentScope) BrokerScopes() []toolbroker.Scope {
	var out []toolbroker.Scope
	for _, sc := range toolbroker.ActionScopes {
		if s.Allows(string(sc)) {
			out = append(out, sc)
		}
	}
	if s.Allows(string(ScopeRuleCreate)) {
		out = append(out, ScopeRuleCreate)
	}
	return out
}

// ScopeRuleCreate is the action scope of rule proposals (mux-ai.md "Rules").
const ScopeRuleCreate toolbroker.Scope = "rule.create"

// sendWords are the words that ask mux to send something itself. A request to be reminded to send
// ("remind me to send Bob the report") asks the user to send, so it is taken out first.
var (
	sendWords    = regexp.MustCompile(`\b(send|reply|respond|forward)\b`)
	remindToSend = regexp.MustCompile(`\bremind me (to |that i should |that i need to )?(send|reply|respond|forward)\b`)
)

// AsksToSend reports whether a trusted user text (a follow-up's stored instruction, or the user's
// message that asked for a rule) asks mux itself to send or reply. Background turns may send
// without a tap only when it does (mux-ai.md "Sending from background turns").
func AsksToSend(text string) bool {
	t := remindToSend.ReplaceAllString(strings.ToLower(text), "")
	return sendWords.MatchString(t)
}

// WithoutSends is the intent with sending taken out; drafts and the other families stay.
func (s IntentScope) WithoutSends() IntentScope {
	out := IntentScope{Actions: map[string]bool{}, Denied: map[string]bool{}}
	for k, v := range s.Actions {
		out.Actions[k] = v
	}
	for k, v := range s.Denied {
		out.Denied[k] = v
	}
	out.Denied[string(toolbroker.ScopeChatSend)] = true
	out.Denied[string(toolbroker.ScopeEmailSend)] = true
	return out
}

// Keys lists the actions the intent allows, sorted, for diagnostics.
func (s IntentScope) Keys() []string {
	out := make([]string, 0, len(s.Actions))
	for k, v := range s.Actions {
		if v {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}
