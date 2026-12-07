package localmx

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// CallInfo describes a call item (chat-networks.md, "Incoming calls").
type CallInfo struct {
	State string `json:"state"` // "ringing", "missed", "ended", "rejected", "blocked" or "voicemail"
	Type  string `json:"type"`  // "voice" or "video"
	// Phone calls (phone.md) also say which way they went, how long they took, on which SIM and
	// with which number.
	Direction   string `json:"direction,omitempty"` // "incoming" or "outgoing"
	DurationSec int    `json:"duration,omitempty"`
	SIM         string `json:"sim,omitempty"`
	Number      string `json:"number,omitempty"`
}

// CallEventType is the event type of call items most adds itself, such as WhatsApp missed calls.
const CallEventType = "most.call"

type callContent struct {
	MsgType string `json:"msgtype"`
	Body    string `json:"body"`
	Action  *struct {
		Type     string `json:"type"`
		CallType string `json:"call_type"`
	} `json:"com.beeper.action_message"`
	State       string `json:"most.call_state"`
	Direction   string `json:"most.call_direction"`
	DurationSec int    `json:"most.call_duration"`
	SIM         string `json:"most.call_sim"`
	Number      string `json:"most.call_number"`
}

// telegramCallNotice matches the notice mautrix-telegram writes for messageActionPhoneCall, which
// carries no call action.
var telegramCallNotice = regexp.MustCompile(`^(Video call|Call) (missed|disconnected|ended|rejected)\b(?: \(([^)]*)\))?`)

// telegramGroupCall matches mautrix-telegram's MessageActionGroupCall bodies: "Started a video
// chat", or "Ended the video chat (1h 2m 3s)" with its length.
var telegramGroupCall = regexp.MustCompile(`^(?:Started a video chat|Ended the video chat(?: \(([^)]*)\))?)$`)

// shortCallLength is LINE's call length at the end of its call message: "(1m05s)" or "(45s)".
var shortCallLength = regexp.MustCompile(`\((?:(\d+)m)?(\d+)s\)$`)

// bodyCallLength reads a call's length from the text a connector wrote, in seconds; 0 if none.
func bodyCallLength(body string) int {
	if m := shortCallLength.FindStringSubmatch(body); m != nil {
		mins, _ := strconv.Atoi(m[1])
		secs, _ := strconv.Atoi(m[2])
		return mins*60 + secs
	}
	if i := strings.LastIndex(body, "("); i >= 0 && strings.HasSuffix(body, ")") {
		return parseWordsDuration(body[i:])
	}
	return 0
}

// durationPart is one "<n> <unit>" of mautrix's exfmt.Duration, such as "2 minutes".
var durationPart = regexp.MustCompile(`(\d+) (week|day|hour|minute|second)s?`)

// parseWordsDuration reads mautrix's exfmt.Duration text ("1 hour, 2 minutes and 3 seconds") in
// seconds; 0 when it has no part.
func parseWordsDuration(s string) int {
	unit := map[string]int{"week": 604800, "day": 86400, "hour": 3600, "minute": 60, "second": 1}
	total := 0
	for _, m := range durationPart.FindAllStringSubmatch(s, -1) {
		n, _ := strconv.Atoi(m[1])
		total += n * unit[m[2]]
	}
	return total
}

// CallInfoOf reports whether an event is a call and what kind, from the connectors' call messages.
func CallInfoOf(evtType string, content []byte) *CallInfo {
	if evtType != "m.room.message" && evtType != CallEventType {
		return nil
	}
	var c callContent
	if json.Unmarshal(content, &c) != nil {
		return nil
	}
	body := strings.TrimSpace(c.Body)
	if c.Action != nil && c.Action.Type == "call" {
		info := &CallInfo{Type: "voice"}
		if c.Action.CallType == "video" || strings.Contains(strings.ToLower(body), "video") {
			info.Type = "video"
		}
		info.Direction, info.DurationSec, info.SIM, info.Number = c.Direction, c.DurationSec, c.SIM, c.Number
		if info.DurationSec == 0 {
			info.DurationSec = bodyCallLength(body)
		}
		lower := strings.ToLower(body)
		switch {
		case c.State != "":
			info.State = c.State
		case telegramGroupCall.MatchString(body):
			// A Telegram group voice chat starting or ending: nobody is calling the user, so it
			// never rings (chat-networks.md "Incoming calls").
			info.State = "group"
			if m := telegramGroupCall.FindStringSubmatch(body); m[1] != "" {
				info.DurationSec = parseWordsDuration(m[1])
			}
		case strings.Contains(lower, "missed"):
			info.State = "missed"
		case strings.HasPrefix(lower, "incoming") || strings.HasPrefix(lower, "started a"):
			// WhatsApp's CallOffer and Telegram's updatePhoneCall: the call is ringing.
			info.State = "ringing"
		default:
			info.State = "ended"
		}
		return info
	}
	if c.MsgType == "m.notice" {
		if m := telegramCallNotice.FindStringSubmatch(body); m != nil {
			info := &CallInfo{Type: "voice", State: m[2], DurationSec: parseWordsDuration(m[3])}
			if m[1] == "Video call" {
				info.Type = "video"
			}
			if info.State == "disconnected" {
				info.State = "ended"
			}
			return info
		}
	}
	return nil
}

// CallSummary is the timeline text of a call item.
func CallSummary(info *CallInfo, original string) string {
	kind := "voice call"
	if info.Type == "video" {
		kind = "video call"
	}
	switch info.State {
	case "ringing":
		return "Incoming " + kind
	case "missed":
		return "Missed " + kind
	case "rejected":
		return "Declined " + kind
	case "group":
		return "Group " + kind
	default:
		if original != "" {
			return oneLine(original)
		}
		return strings.ToUpper(kind[:1]) + kind[1:]
	}
}

// WithCallFields adds the call's state, type and length to a connector's call event, as the
// most.call_* fields and the call action, so the hub and the timeline read one structured shape
// whatever the connector wrote (views.md "Bubbles"). Fields the event already has are kept.
func WithCallFields(content []byte, info *CallInfo) []byte {
	if info == nil {
		return content
	}
	var m map[string]any
	if json.Unmarshal(content, &m) != nil || m == nil {
		return content
	}
	if _, ok := m["most.call_state"]; !ok && info.State != "" {
		m["most.call_state"] = info.State
	}
	if _, ok := m["most.call_duration"]; !ok && info.DurationSec > 0 {
		m["most.call_duration"] = info.DurationSec
	}
	action, _ := m["com.beeper.action_message"].(map[string]any)
	if action == nil {
		action = map[string]any{"type": "call"}
	}
	if t, _ := action["call_type"].(string); t != "voice" && t != "video" {
		action["call_type"] = info.Type
	}
	m["com.beeper.action_message"] = action
	out, err := json.Marshal(m)
	if err != nil {
		return content
	}
	return out
}

// OwnCall corrects a call the user placed that a connector labels missed (LINE labels every
// unanswered call so, Telegram says "Call missed" to the caller): nobody missed the user's own
// call, so it is an unanswered outgoing call (views.md "Bubbles"). Other calls pass unchanged.
func OwnCall(payload []byte, info *CallInfo, summary string) ([]byte, string) {
	if info == nil || info.State != "missed" {
		return payload, summary
	}
	var m map[string]any
	if json.Unmarshal(payload, &m) != nil || m == nil {
		return payload, summary
	}
	m["most.call_state"], m["most.call_direction"] = "ended", "outgoing"
	out, err := json.Marshal(m)
	if err != nil {
		return payload, summary
	}
	kind := "voice call"
	if info.Type == "video" {
		kind = "video call"
	}
	return out, "Outgoing " + kind
}
