package irc

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"maunium.net/go/mautrix/bridgev2/networkid"
)

// casefold folds a nick or channel name with the server's CASEMAPPING (rfc1459 by default), so
// "Alice" and "alice" (and "[x]" and "{x}") are the same name.
func casefold(mapping, s string) string {
	b := []byte(s)
	for i, ch := range b {
		switch {
		case ch >= 'A' && ch <= 'Z':
			b[i] = ch + ('a' - 'A')
		case mapping == "ascii":
		case ch == '[':
			b[i] = '{'
		case ch == ']':
			b[i] = '}'
		case ch == '\\':
			b[i] = '|'
		case ch == '~' && mapping != "strict-rfc1459":
			b[i] = '^'
		}
	}
	return string(b)
}

// portalID is the portal of a channel or query on one network of a login: the folded target, after
// the bouncer network's ID when there is one.
func portalID(netKey, folded string) networkid.PortalID {
	if netKey == "" {
		return networkid.PortalID(folded)
	}
	return networkid.PortalID(netKey + " " + folded)
}

// splitPortalID reverses portalID.
func splitPortalID(id networkid.PortalID) (netKey, folded string) {
	s := string(id)
	if i := strings.IndexByte(s, ' '); i >= 0 {
		return s[:i], s[i+1:]
	}
	return "", s
}

// ghostID is the ghost of a nick on a network: "<network host>/<folded nick>" (irc.md "Identities").
func ghostID(prefix, foldedNick string) networkid.UserID {
	return networkid.UserID(prefix + "/" + foldedNick)
}

// splitGhostID reverses ghostID; nicks never contain "/".
func splitGhostID(id networkid.UserID) (prefix, foldedNick string) {
	s := string(id)
	i := strings.LastIndexByte(s, '/')
	if i < 0 {
		return "", s
	}
	return s[:i], s[i+1:]
}

// syntheticPrefix marks message IDs most made for messages without a server msgid.
const syntheticPrefix = "h:"

// messageID is a message's ID: the server's msgid, or one made from its time, sender, target and
// text, so a replay of the same message gets the same ID (irc.md "History").
func messageID(msgid string, ts time.Time, sender, target, text string) networkid.MessageID {
	if msgid != "" {
		return networkid.MessageID(msgid)
	}
	sum := sha256.Sum256([]byte(strconv.FormatInt(ts.UnixMilli(), 10) + "\x00" + sender + "\x00" + target + "\x00" + text))
	return networkid.MessageID(syntheticPrefix + hex.EncodeToString(sum[:12]))
}

// isServerMsgID reports whether a message ID is the server's, so tags may refer to it.
func isServerMsgID(id networkid.MessageID) bool {
	return id != "" && !strings.HasPrefix(string(id), syntheticPrefix)
}

// serverTime formats a time for the server-time and chathistory timestamps.
func serverTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// parseServerTime reads a server-time tag; zero when absent or malformed.
func parseServerTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// parseChannels reads the channels field: comma- or space-separated names, "#" added where missing,
// duplicates dropped.
func parseChannels(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		if f == "" {
			continue
		}
		if !strings.ContainsAny(f[:1], "#&+!") {
			f = "#" + f
		}
		if k := casefold("rfc1459", f); !seen[k] {
			seen[k] = true
			out = append(out, f)
		}
	}
	return out
}

// splitText splits a message into IRC lines: one per line of the text, each at most limit bytes,
// broken at the last space where possible and never inside a UTF-8 character.
func splitText(text string, limit int) []string {
	if limit < 16 {
		limit = 16
	}
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		for len(line) > limit {
			cut := limit
			for cut > 0 && !utf8.RuneStart(line[cut]) {
				cut--
			}
			if sp := strings.LastIndexByte(line[:cut], ' '); sp > limit/2 {
				cut = sp
			}
			out = append(out, line[:cut])
			line = strings.TrimLeft(line[cut:], " ")
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}
