package people

import (
	"net/url"
	"strings"
)

// Identifier matching (people.md "Identifier matching"): profile links, handles and addresses for
// an account on some network, normalized to that network's canonical key "<network>:<value>".

// keyLabels names each canonical key's network for suggestion reasons.
var keyLabels = map[string]string{
	"linkedin": "LinkedIn", "instagram": "Instagram", "x": "X", "github": "GitHub", "reddit": "Reddit",
	"telegram": "Telegram", "facebook": "Facebook", "matrix": "Matrix", "xmpp": "XMPP",
}

// CanonicalKey turns a profile URL, a handle URI or an address for an account on a network into
// its canonical key, or "" when it names none.
func CanonicalKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "xmpp:"):
		return xmppKey(raw[len("xmpp:"):])
	case strings.HasPrefix(raw, "@") && strings.Count(raw, ":") == 1 && !strings.Contains(raw, "/"):
		return matrixKey(raw)
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	host = strings.TrimPrefix(host, "m.")
	host = strings.TrimPrefix(host, "mobile.")
	parts := strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })
	first := func() string {
		if len(parts) == 0 {
			return ""
		}
		return strings.ToLower(strings.TrimPrefix(parts[0], "@"))
	}
	key := func(network, value string) string {
		if value == "" || !handleText(value) {
			return ""
		}
		return network + ":" + value
	}
	switch {
	case host == "linkedin.com" || strings.HasSuffix(host, ".linkedin.com"):
		if len(parts) >= 2 && parts[0] == "in" {
			return key("linkedin", strings.ToLower(parts[1]))
		}
	case host == "instagram.com":
		return key("instagram", first())
	case host == "x.com" || host == "twitter.com":
		return key("x", first())
	case host == "github.com":
		return key("github", first())
	case host == "reddit.com" || host == "old.reddit.com":
		if len(parts) >= 2 && (parts[0] == "u" || parts[0] == "user") {
			return key("reddit", strings.ToLower(parts[1]))
		}
	case host == "t.me" || host == "telegram.me":
		return key("telegram", first())
	case host == "facebook.com" || host == "fb.com":
		if len(parts) >= 1 && parts[0] == "profile.php" {
			if id := u.Query().Get("id"); id != "" && allDigits(id) {
				return "facebook:id:" + id
			}
			return ""
		}
		return key("facebook", first())
	case host == "matrix.to":
		return matrixKey(strings.TrimPrefix(u.Fragment, "/"))
	}
	return ""
}

// liveKey is the canonical key a live identity verifies about itself: its handle or its ID on a
// network whose IDs are handles, or "".
func liveKey(network, nativeID, handle string) string {
	h := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(handle), "@"))
	if _, rest, found := strings.Cut(h, ":"); found && rest != "" && network != "matrix" && network != "xmpp" {
		h = rest // "instagram:alice" is the handle "alice"
	}
	switch network {
	case "linkedin", "instagram", "x", "reddit", "telegram":
		if h != "" && handleText(h) && !(network == "linkedin" && strings.EqualFold(h, nativeID)) {
			return network + ":" + h
		}
	case "messenger":
		if h != "" && handleText(h) {
			return "facebook:" + h
		}
	case "github":
		return CanonicalKey("https://github.com/" + nativeID)
	case "matrix":
		return matrixKey(nativeID)
	case "xmpp":
		return xmppKey(nativeID)
	}
	return ""
}

func matrixKey(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	local, server, ok := strings.Cut(strings.TrimPrefix(id, "@"), ":")
	if !strings.HasPrefix(id, "@") || !ok || local == "" || server == "" || strings.ContainsAny(id, " /") {
		return ""
	}
	return "matrix:@" + local + ":" + server
}

func xmppKey(jid string) string {
	jid = strings.ToLower(strings.TrimSpace(jid))
	jid, _, _ = strings.Cut(jid, "?")
	jid, _, _ = strings.Cut(jid, "/")
	local, domain, ok := strings.Cut(jid, "@")
	if !ok || local == "" || domain == "" || strings.ContainsAny(jid, " :") {
		return ""
	}
	return "xmpp:" + jid
}

// handleText accepts a handle of letters, digits and the punctuation handles use.
func handleText(s string) bool {
	if len(s) > 300 {
		return false
	}
	for _, r := range s {
		if !(r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r > 127) {
			return false
		}
	}
	return true
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// keyNetworkLabel names a canonical key's network, such as "LinkedIn".
func keyNetworkLabel(key string) string {
	network, _, _ := strings.Cut(key, ":")
	return keyLabels[network]
}

// addCardLinkKeys joins a contact card with the identity its link names (people.md "Identifier
// matching"): the user typed the link on their own card, so it is verified when it is one to one,
// on exactly one card and exactly one identity's own key. Other text only suggests.
func addCardLinkKeys(idents []identRow) {
	cards := map[string]map[int]bool{}
	for i, id := range idents {
		for _, ref := range id.social {
			if ref.from == "card" {
				if cards[ref.key] == nil {
					cards[ref.key] = map[int]bool{}
				}
				cards[ref.key][i] = true
			}
		}
	}
	if len(cards) == 0 {
		return
	}
	owners := map[string][]int{}
	for i, id := range idents {
		if id.key != "" && cards[id.key] != nil {
			owners[id.key] = append(owners[id.key], i)
		}
	}
	for key, onCards := range cards {
		if len(onCards) != 1 || len(owners[key]) != 1 {
			continue
		}
		link := "card-link:" + key
		for i := range onCards {
			idents[i].Keys = append(idents[i].Keys, link)
		}
		idents[owners[key][0]].Keys = append(idents[owners[key][0]].Keys, link)
	}
}
