package people

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"most/core/store"
)

// Suggestion proposes merging two persons that look like the same person (people.md).
type Suggestion struct {
	// ID is derived from the members' identities, so it survives recomputation.
	ID string `json:"id"`
	// PersonIDs are the two persons, in person order.
	PersonIDs [2]int64 `json:"person_ids"`
	// Reason says why, in plain words: "Similar names", or "Name in your contacts" when a contact
	// card's name matched (people.md "Suggestions").
	Reason string `json:"reason"`
	// Score ranks suggestions, highest first (people.md "Tiers and directory identities").
	Score int `json:"score"`
	// pictureEvidence is secondary evidence on a name or handle edge.
	pictureEvidence bool
	// refsA and refsB are the identities of the two persons, for the dismiss op.
	refsA, refsB []Ref
}

// nameWords splits a name into its comparable words: case-, accent- and punctuation-insensitive,
// keeping words of at least three letters.
func nameWords(name string) []string {
	folded := strings.ToLower(stripAccents(name))
	fields := strings.FieldsFunc(folded, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	var out []string
	seen := map[string]bool{}
	for _, f := range fields {
		letters := 0
		for _, r := range f {
			if unicode.IsLetter(r) {
				letters++
			}
		}
		if letters < 3 || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

var apostrophes = strings.NewReplacer("'", "", "’", "", "ʼ", "", "`", "")

// nameWordsAll folds a name like nameWords (case, accents, punctuation) but keeps every word that has
// a letter, in order, for exact full-name comparison.
func nameWordsAll(name string) []string {
	// An apostrophe is part of its word: "Dave's" is one word, not "dave" and "s" (people.md).
	folded := apostrophes.Replace(stripAccents(name))
	fields := strings.FieldsFunc(strings.ToLower(folded), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	var out []string
	for _, f := range fields {
		for _, r := range f {
			if unicode.IsLetter(r) {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// suggest finds pairs of persons on different networks, with no shared key, whose names are similar:
// every word of one name appears in the other. Self, split-apart and dismissed pairs are skipped.
func (e *Engine) suggest(ctx context.Context, snap *snapshot, g *grouping, plans []*personPlan, excluded map[int64]bool, strict bool) []*Suggestion {
	// Hidden and blocked people never take part in a suggestion (people.md "Hide").
	if concealed, err := e.s.ConcealedPersonIDs(ctx); err == nil && len(concealed) > 0 {
		merged := make(map[int64]bool, len(excluded)+len(concealed))
		for id := range excluded {
			merged[id] = excluded[id]
		}
		for id := range concealed {
			merged[id] = true
		}
		excluded = merged
	}
	type cand struct {
		plan      *personPlan
		networks  map[string]bool
		names     [][]string
		typoNames [][]string
		fullNames map[string]bool
		keys      map[string]bool
		// cardNames are the names (joined words) that come from contact cards.
		cardNames map[string]bool
		// hasChat is true when the person has a chat or email identity that is not directory-only.
		hasChat bool
		// hasCard is true when the person has a contact card.
		hasCard bool
		// hasPhoto is true when the person has a face the user named in Google Photos.
		hasPhoto bool
		// directory is true for a person of directory-only identities (no chat, no card).
		directory bool
		// relation is the strongest directory relation of its identities.
		relation int
		// known is true when the user has a real relationship with one of its identities
		// (people.md "Suggestions"); only known persons are suggested.
		known bool
	}
	nearbyNames := map[int64]string{}
	nearbyNameOwners := map[string]int64{}
	ambiguousNearbyNames := map[string]bool{}
	for _, p := range plans {
		if p.self || excluded[p.id] {
			continue
		}
		for _, i := range p.members {
			id := snap.idents[i]
			if !IsNearbyNetwork(id.Ref.Network) {
				continue
			}
			alias, trusted, err := e.nearbyAlias(ctx, id.ID, id.Ref)
			if err != nil || !trusted {
				continue
			}
			nearbyNames[id.ID] = alias
			key := strings.Join(personNameWords(alias), " ")
			if owner, exists := nearbyNameOwners[key]; exists && owner != p.id {
				ambiguousNearbyNames[key] = true
			}
			nearbyNameOwners[key] = p.id
		}
	}
	cands := make([]*cand, len(plans))
	index := map[string][]int{}      // word → candidate indexes, ascending
	nonDir := map[string][]int{}     // the same, without directory persons
	canonIndex := map[string][]int{} // nickname-folded word → candidate indexes, ascending
	for ci, p := range plans {
		c := &cand{plan: p, networks: map[string]bool{}, keys: map[string]bool{}, cardNames: map[string]bool{}}
		cands[ci] = c
		if p.self || excluded[p.id] || snap.onlyInMarketplace(p.members) {
			continue
		}
		seenName := map[string]bool{}
		seenTypoName := map[string]bool{}
		addName := func(name string, card bool) {
			if looksLikePhone(name) {
				return
			}
			if strict {
				if full := fullName(name); full != "" {
					if c.fullNames == nil {
						c.fullNames = map[string]bool{}
					}
					c.fullNames[full] = true
				}
			}
			words := personNameWords(name)
			key := strings.Join(words, " ")
			if len(words) == 0 {
				return
			}
			if card {
				c.cardNames[key] = true
			}
			if !strict && len(words) >= 2 && isNameText(name) && !seenTypoName[key] {
				c.typoNames = append(c.typoNames, words)
				seenTypoName[key] = true
			}
			if seenName[key] {
				return
			}
			seenName[key] = true
			c.names = append(c.names, words)
		}
		hasNearby := false
		for _, i := range p.members {
			hasNearby = hasNearby || IsNearbyNetwork(snap.idents[i].Ref.Network)
		}
		if !hasNearby && (p.tier != TierDirectory || !onlySearch(snap, p.members)) {
			addName(p.name, false)
		}
		for _, i := range p.members {
			id := snap.idents[i]
			// Identities known only from a live search or lookup are never suggested, nor is an
			// unnamed Google Photos face group: it has no name to compare (google-photos.md).
			if id.searchOnly || (id.Ref.Network == "gphotos" && strings.HasPrefix(id.Ref.NativeID, "unnamed/")) {
				continue
			}
			if IsNearbyNetwork(id.Ref.Network) {
				alias, trusted := nearbyNames[id.ID]
				if !trusted || ambiguousNearbyNames[strings.Join(personNameWords(alias), " ")] {
					continue
				}
				id.Name, id.known = alias, true
			}
			if id.known {
				c.known = true
			}
			// Contact cards count as names, not as networks (people.md "Suggestions"), so a contact
			// saved twice, or a card and a chat identity, can still be suggested.
			card := IsContactNetwork(id.Ref.Network)
			if id.Ref.Network == "gphotos" {
				c.hasPhoto = true
			}
			if card {
				c.hasCard = true
			} else {
				if !id.dirOnly {
					c.hasChat = true
				}
				c.networks[suggestionNetwork(id.Ref)] = true
				c.relation = max(c.relation, id.relation)
			}
			for _, k := range id.Keys {
				c.keys[k] = true
			}
			addName(id.Name, card)
		}
		words := map[string]bool{}
		for _, n := range c.names {
			for _, w := range n {
				words[w] = true
			}
		}
		// A named photo face is the user's own label, like a card (people.md "Suggestions").
		c.directory = !c.hasChat && !c.hasCard && !c.hasPhoto && len(c.networks) > 0
		for w := range words {
			index[w] = append(index[w], ci)
			if !c.directory {
				nonDir[w] = append(nonDir[w], ci)
			}
		}
		canon := map[string]bool{}
		for _, n := range c.names {
			for _, w := range canonicalWords(n) {
				canon[w] = true
			}
		}
		for w := range canon {
			canonIndex[w] = append(canonIndex[w], ci)
		}
	}
	for w := range index {
		sort.Ints(index[w])
		sort.Ints(nonDir[w])
	}
	for w := range canonIndex {
		sort.Ints(canonIndex[w])
	}

	// curated persons are only the user's own labels: a contact card or a named photo face.
	curated := func(c *cand) bool { return (c.hasCard || c.hasPhoto) && !c.hasChat }
	photoOnly := func(c *cand) bool { return c.hasPhoto && !c.hasChat && !c.hasCard }
	eligibleNamePair := func(a, b *cand) bool {
		cardAndDirectory := (curated(a) && b.directory) || (curated(b) && a.directory)
		photoAndCard := (photoOnly(a) && curated(b)) || (photoOnly(b) && curated(a))
		return b.known && (a.hasChat || b.hasChat || cardAndDirectory || photoAndCard) && !(a.directory && b.directory) &&
			disjoint(a.networks, b.networks) && disjoint(a.keys, b.keys)
	}
	// A photo face ranks below the same match between chat or card persons.
	photoPenalty := func(a, b *cand) int {
		if photoOnly(a) || photoOnly(b) {
			return -3
		}
		return 0
	}
	evaluated := map[[2]int]*Suggestion{}
	var out []*Suggestion
	add := func(pair [2]int, reason string, score int) {
		first, second := cands[pair[0]].plan, cands[pair[1]].plan
		s := &Suggestion{PersonIDs: [2]int64{first.id, second.id}, Reason: reason, Score: score}
		for _, i := range first.members {
			s.refsA = append(s.refsA, snap.idents[i].Ref)
		}
		for _, i := range second.members {
			s.refsB = append(s.refsB, snap.idents[i].Ref)
		}
		s.ID = suggestionID(s.refsA, s.refsB)
		evaluated[pair] = s
		out = append(out, s)
	}
	for ai, a := range cands {
		// Strangers (search results, lookups, workspace members, people seen only in big groups)
		// are never suggested, nor pulled into a cluster (people.md "Suggestions").
		if a.plan.self || !a.known {
			continue
		}
		// A directory person only pairs with persons that are not, so it searches the smaller index.
		idx := index
		if a.directory {
			idx = nonDir
		}
		for _, words := range a.names {
			// Persons whose names contain every word of this name, intersecting from the rarest word.
			order := append([]string(nil), words...)
			sort.SliceStable(order, func(i, j int) bool { return len(idx[order[i]]) < len(idx[order[j]]) })
			var hits []int
			for wi, w := range order {
				if wi == 0 {
					hits = append([]int(nil), idx[w]...)
					continue
				}
				hits = intersect(hits, idx[w])
				if len(hits) == 0 {
					break
				}
			}
			for _, bi := range hits {
				if bi == ai {
					continue
				}
				pk := [2]int{min(ai, bi), max(ai, bi)}
				if _, seen := evaluated[pk]; seen {
					continue
				}
				b := cands[bi]
				// Two persons without chats are suggested only when one is a contact card and the
				// other a directory person; two directory persons never are.
				if !eligibleNamePair(a, b) || !containsName(b.names, words) {
					continue
				}
				// A one-word name against a directory person must match exactly one directory person.
				if len(words) == 1 && (a.directory || b.directory) && len(index[words[0]])-len(nonDir[words[0]]) > 1 {
					continue
				}
				if strict && disjoint(a.fullNames, b.fullNames) {
					continue
				}
				evaluated[pk] = nil
				if g.keptApart(a.plan.members, b.plan.members) || g.wasDismissed(a.plan.members, b.plan.members) {
					continue
				}
				reason := "Similar names"
				if a.cardNames[strings.Join(words, " ")] || cardHas(b.cardNames, words) {
					reason = "Name in your contacts"
				}
				add(pk, reason, suggestionScore(a.names, b.names, words, a.hasCard || b.hasCard, max(a.relation, b.relation))+photoPenalty(a, b))
			}
		}
	}
	// Text that names another identity's canonical key (people.md "Identifier matching"): a GitHub
	// profile's social account or a contact card's link. A suggestion, never an automatic link.
	byHandle := map[string][]int{}
	for ci, c := range cands {
		if c.plan.self {
			continue
		}
		for _, i := range c.plan.members {
			if k := snap.idents[i].key; k != "" && !IsNearbyNetwork(snap.idents[i].Ref.Network) {
				byHandle[k] = append(byHandle[k], ci)
			}
		}
	}
	for ai, a := range cands {
		if a.plan.self || !a.known {
			continue
		}
		for _, i := range a.plan.members {
			if IsNearbyNetwork(snap.idents[i].Ref.Network) {
				continue
			}
			for _, ref := range snap.idents[i].social {
				for _, bi := range byHandle[ref.key] {
					b := cands[bi]
					pk := [2]int{min(ai, bi), max(ai, bi)}
					if _, seen := evaluated[pk]; bi == ai || seen || !b.known || !disjoint(a.keys, b.keys) {
						continue
					}
					evaluated[pk] = nil
					if g.keptApart(a.plan.members, b.plan.members) || g.wasDismissed(a.plan.members, b.plan.members) {
						continue
					}
					add(pk, socialReason(ref), 12+2*max(a.relation, b.relation))
				}
			}
		}
	}
	// A phone or email several contacts share joins nobody (people.md "Shared numbers and
	// addresses"): an identity that carries it is suggested with each card that holds it.
	cardsOfShared := map[string][]int{}
	for ci, c := range cands {
		if c.plan.self {
			continue
		}
		for _, i := range c.plan.members {
			for _, k := range snap.idents[i].sharedCard {
				cardsOfShared[k] = append(cardsOfShared[k], ci)
			}
		}
	}
	for ai, a := range cands {
		if a.plan.self || !a.known {
			continue
		}
		for _, i := range a.plan.members {
			for _, k := range snap.idents[i].sharedLoose {
				for _, bi := range cardsOfShared[k] {
					pk := [2]int{min(ai, bi), max(ai, bi)}
					if _, seen := evaluated[pk]; bi == ai || seen {
						continue
					}
					b := cands[bi]
					evaluated[pk] = nil
					if g.keptApart(a.plan.members, b.plan.members) || g.wasDismissed(a.plan.members, b.plan.members) {
						continue
					}
					reason := "Shared number in your contacts"
					if strings.HasPrefix(k, "email:") {
						reason = "Shared email in your contacts"
					}
					add(pk, reason, 10+2*max(a.relation, b.relation))
				}
			}
		}
	}
	if avatars := e.AvatarIndex; avatars != nil {
		var owners []avatarOwner
		byPerson := map[int64]int{}
		if !strict {
			for ci, c := range cands {
				if c.plan.self || excluded[c.plan.id] || snap.onlyInMarketplace(c.plan.members) {
					continue
				}
				for _, index := range c.plan.members {
					ident := snap.idents[index]
					if ident.searchOnly || ident.Ref.Network == "gphotos" {
						continue
					}
					if hash := avatarBlobHash(ident.Avatar); hash != "" {
						owners = append(owners, avatarOwner{hash: hash, person: c.plan.id})
						byPerson[c.plan.id] = ci
					}
				}
			}
		}
		for _, pair := range avatars.observe(sortedAvatarOwners(owners)) {
			ai, aOK := byPerson[pair[0]]
			bi, bOK := byPerson[pair[1]]
			if !aOK || !bOK {
				continue
			}
			pk := [2]int{min(ai, bi), max(ai, bi)}
			a, b := cands[ai], cands[bi]
			if !disjoint(a.keys, b.keys) || g.keptApart(a.plan.members, b.plan.members) || g.wasDismissed(a.plan.members, b.plan.members) {
				continue
			}
			if proposal := evaluated[pk]; proposal != nil {
				proposal.pictureEvidence = true
			} else {
				add(pk, similarPictureReason, -1)
			}
		}
	}
	if !strict {
		for ai, a := range cands {
			if !a.known || len(a.typoNames) == 0 {
				continue
			}
			seen := make(map[int]bool)
			for _, name := range a.typoNames {
				for _, anchor := range name {
					hits := index[anchor]
					if len(hits) > maxSpellingAnchorPeople {
						continue
					}
					for _, bi := range hits {
						if bi <= ai || seen[bi] {
							continue
						}
						seen[bi] = true
						b := cands[bi]
						pk := [2]int{ai, bi}
						if evaluated[pk] != nil || !eligibleNamePair(a, b) || !singleNameSpellingMatch(a.typoNames, b.typoNames) ||
							g.keptApart(a.plan.members, b.plan.members) || g.wasDismissed(a.plan.members, b.plan.members) {
							continue
						}
						add(pk, "Similar name spelling", -2)
					}
				}
			}
		}
	}
	if !strict {
		// Names that share at least two words in any order, nickname forms and one spelling
		// included (people.md "Suggestions").
		common := func(w string) bool { return len(canonIndex[w]) > commonNameWordPeople }
		for ai, a := range cands {
			if a.plan.self || !a.known {
				continue
			}
			near := map[int]bool{}
			for _, n := range a.names {
				for _, w := range canonicalWords(n) {
					if common(w) {
						continue
					}
					for _, bi := range canonIndex[w] {
						near[bi] = true
					}
				}
			}
			order := make([]int, 0, len(near))
			for bi := range near {
				order = append(order, bi)
			}
			sort.Ints(order)
			for _, bi := range order {
				pk := [2]int{min(ai, bi), max(ai, bi)}
				if _, seen := evaluated[pk]; bi == ai || seen {
					continue
				}
				b := cands[bi]
				if !eligibleNamePair(a, b) {
					continue
				}
				best, bestScore := tokenMatch{}, -1<<31
				for _, na := range a.names {
					for _, nb := range b.names {
						m := matchTokens(na, nb)
						if m.count() < 2 || len(m.shared) == 0 {
							continue
						}
						distinct, rare := 0, 0
						for _, w := range m.shared {
							if !common(w) {
								distinct++
							}
							if len(canonIndex[w]) == 2 && len(w) >= 4 {
								rare++
							}
						}
						if m.fuzzy[0] != "" && !common(canonicalWord(m.fuzzy[0])) {
							distinct++
						}
						if distinct == 0 {
							continue
						}
						if score := 2 + 3*rare; score > bestScore {
							best, bestScore = m, score
						}
					}
				}
				if bestScore < 0 {
					continue
				}
				evaluated[pk] = nil
				if g.keptApart(a.plan.members, b.plan.members) || g.wasDismissed(a.plan.members, b.plan.members) {
					continue
				}
				card := 0
				if a.hasCard || b.hasCard {
					card = 4
				}
				add(pk, tokenReason(best), bestScore+card+2*max(a.relation, b.relation)+photoPenalty(a, b))
			}
		}
	}
	out = capPerPerson(out, maxSuggestionsPerPerson)
	sort.Slice(out, func(i, j int) bool {
		if out[i].PersonIDs[0] != out[j].PersonIDs[0] {
			return out[i].PersonIDs[0] < out[j].PersonIDs[0]
		}
		return out[i].PersonIDs[1] < out[j].PersonIDs[1]
	})
	return out
}

const similarPictureReason = "Similar profile pictures"

// commonNameWordPeople is how many of the user's people may share a name word before it stops
// being distinctive on its own ("John", "Smith").
const commonNameWordPeople = 12

// A common word can create too many unrelated pairs to provide useful spelling evidence.
const maxSpellingAnchorPeople = 96

func singleNameSpellingMatch(aNames, bNames [][]string) bool {
	for _, a := range aNames {
		for _, b := range bNames {
			if len(a) == len(b) && singleNameSpellingEdit(a, b) {
				return true
			}
		}
	}
	return false
}

// The sorted, unique name words must share all but one token. The other two
// tokens may differ by one full-word edit, with an unchanged token as evidence.
func singleNameSpellingEdit(a, b []string) bool {
	if len(a) < 2 {
		return false
	}
	var left, right string
	for i, j := 0, 0; i < len(a) || j < len(b); {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			i++
			j++
		case j == len(b) || i < len(a) && a[i] < b[j]:
			if left != "" {
				return false
			}
			left = a[i]
			i++
		default:
			if right != "" {
				return false
			}
			right = b[j]
			j++
		}
	}
	l, r := utf8.RuneCountInString(left), utf8.RuneCountInString(right)
	return l >= minTypoWord && r >= minTypoWord && l <= maxTypoWord && r <= maxTypoWord &&
		editDistance(left, right, 1) == 1
}

// maxSuggestionsPerPerson is how many open suggestions one person shows at most.
const maxSuggestionsPerPerson = 3

// onlySearch reports whether every identity of a person is known only from live searches.
func onlySearch(snap *snapshot, members []int) bool {
	for _, i := range members {
		if !snap.idents[i].searchOnly {
			return false
		}
	}
	return len(members) > 0
}

// suggestionScore ranks a suggestion: a full-name match, a contact card, then the directory
// relation (people.md "Tiers and directory identities").
func suggestionScore(aNames, bNames [][]string, words []string, card bool, relation int) int {
	score := 0
	full := false
	for _, n := range aNames {
		if len(n) == len(words) && containsName([][]string{n}, words) && len(words) >= 2 {
			full = true
		}
	}
	for _, n := range bNames {
		if len(n) == len(words) && containsName([][]string{n}, words) && len(words) >= 2 && full {
			score += 8
			break
		}
	}
	if card {
		score += 4
	}
	return score + 2*relation
}

// capPerPerson keeps, for every person, only its highest-scored suggestions. Ties keep the lower
// person IDs, so the result is deterministic.
func capPerPerson(in []*Suggestion, limit int) []*Suggestion {
	sorted := append([]*Suggestion(nil), in...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Score != sorted[j].Score {
			return sorted[i].Score > sorted[j].Score
		}
		if sorted[i].PersonIDs[0] != sorted[j].PersonIDs[0] {
			return sorted[i].PersonIDs[0] < sorted[j].PersonIDs[0]
		}
		return sorted[i].PersonIDs[1] < sorted[j].PersonIDs[1]
	})
	count := map[int64]int{}
	var out []*Suggestion
	for _, s := range sorted {
		if count[s.PersonIDs[0]] >= limit || count[s.PersonIDs[1]] >= limit {
			continue
		}
		count[s.PersonIDs[0]]++
		count[s.PersonIDs[1]]++
		out = append(out, s)
	}
	return out
}

// cardHas reports whether one of a person's contact-card names contains every word.
func cardHas(cardNames map[string]bool, words []string) bool {
	for key := range cardNames {
		if containsName([][]string{strings.Fields(key)}, words) {
			return true
		}
	}
	return false
}

func containsName(names [][]string, words []string) bool {
	for _, n := range names {
		all := true
		for _, w := range words {
			if !contains(n, w) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

func contains(sorted []string, w string) bool {
	i := sort.SearchStrings(sorted, w)
	return i < len(sorted) && sorted[i] == w
}

func intersect(a, b []int) []int {
	var out []int
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, a[i])
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return out
}

func disjoint(a, b map[string]bool) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	for k := range a {
		if b[k] {
			return false
		}
	}
	return true
}

func suggestionID(a, b []Ref) string {
	all := append(append([]Ref(nil), a...), b...)
	sort.Slice(all, func(i, j int) bool { return all[i].less(all[j]) })
	h := sha256.New()
	for _, r := range all {
		h.Write([]byte(r.Network))
		h.Write([]byte{0})
		h.Write([]byte(r.NativeID))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:20]
}

func sameSuggestions(a, b []*Suggestion) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].PersonIDs != b[i].PersonIDs || a[i].Reason != b[i].Reason ||
			a[i].pictureEvidence != b[i].pictureEvidence {
			return false
		}
	}
	return true
}

// suggestionNetwork is the network an identity counts as for the rule that suggested persons share
// no network (people.md "Suggestions"). An imported export record counts as its export, not as the
// live network it is filed under, so a person holding only a LinkedIn connection from an export can
// still be suggested against the live LinkedIn record of the same person.
func suggestionNetwork(ref Ref) string {
	if store.IsLinkedInArchiveIdentity(ref.Network, ref.NativeID) {
		return store.LinkedInExportNetwork
	}
	// A WhatsApp privacy ID (LID) without its phone number is the same account as a phone-number
	// identity, seen another way: it can be suggested with the person that holds the phone one.
	if ref.Network == "whatsapp" && strings.HasPrefix(ref.NativeID, "lid-") {
		return "whatsapp-lid"
	}
	return ref.Network
}
