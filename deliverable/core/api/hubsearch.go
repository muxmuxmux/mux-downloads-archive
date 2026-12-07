package api

import (
	"sort"
	"strings"
	"time"

	"most/core/graph"
	"most/core/people"
	"most/core/sources/gphotos"
	"most/core/store"
)

// Hub search (views.md "Hub search"): one list of people, chats and messages ranked by
// searchrank.go. Candidates come from the full-text index and an in-memory scan of names and
// Graph's terms; the rerank is in memory.

// RankedResult is one entry of hub search's ranked list.
type RankedResult struct {
	// Kind is person, chat or message.
	Kind  string  `json:"kind"`
	Score float64 `json:"score"`
	// Type is a message's content type (message, photo, video, file, audio, location, link, event, call).
	Type string `json:"type,omitempty"`
	// Reason says why a person matched ("Lives in Bratislava", "Works at Initech").
	Reason string     `json:"reason,omitempty"`
	Person *PeopleRow `json:"person,omitempty"`
	// Chat is a chat hit or the full thread to open for a merged person hit.
	Chat *store.Thread `json:"chat,omitempty"`
	// PersonThread supplies the exact in-scope action target when Chat is not used for navigation.
	PersonThread *store.Thread `json:"person_thread,omitempty"`
	Message      *searchResult `json:"message,omitempty"`
	// Tracking is a delivery, flight, booking or trip (tracking.md "In search").
	Tracking *TrackingHit `json:"tracking,omitempty"`
	// ConversationTitle is a message's conversation, for the row.
	ConversationTitle string `json:"conversation_title,omitempty"`
}

// hubSearchIn is what the ranked list is built from.
type hubSearchIn struct {
	query       string
	types       []string
	scoped      bool
	includeSelf bool
	// inConvs and inPersons are the profile's scope while scoped.
	inConvs, inPersons map[int64]bool
	// threads are the hub's threads in scope; found are the persons the people search matched.
	threads     []*store.Thread
	chats       []threadTitleHit
	found       []*people.PersonSummary
	photoNames  []gphotos.SearchName
	exactEmail  string
	exactPeople map[int64][]int64
	now         int64
}

// personHit is the best way a person matched.
type personHit struct {
	match, field float64
	reason       string
}

func (h personHit) better(o personHit) bool { return h.match*h.field > o.match*o.field }

type threadTitleHit struct {
	thread *store.Thread
	grade  people.NameMatch
}

// The thread list already reflects the selected rail and profile. Aliases
// come only from conversations that contributed to that same projection.
func matchThreadTitles(threads []*store.Thread, query string) []threadTitleHit {
	var hits []threadTitleHit
	for _, thread := range threads {
		var grade people.NameMatch
		if thread.Kind == "group" {
			grade = people.MatchFoldedTitle(people.Fold(thread.Title), query)
			for _, alias := range thread.SearchAliases {
				grade = max(grade, people.MatchFoldedTitle(people.Fold(alias), query))
			}
		} else {
			grade = people.MatchFoldedName(people.Fold(thread.Title), query)
		}
		if grade != people.NameNoMatch {
			hits = append(hits, threadTitleHit{thread: thread, grade: grade})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].grade > hits[j].grade })
	return hits
}

func (c *Core) hubSearch(in hubSearchIn) ([]*RankedResult, error) {
	ctx := c.ctx
	if in.now == 0 {
		in.now = time.Now().UnixMilli()
	}
	fq := people.Fold(in.query)
	// A blocked person's archived thread never appears in search (people.md "Block in mux").
	visible := in.threads[:0:0]
	for _, t := range in.threads {
		if !t.Blocked {
			visible = append(visible, t)
		}
	}
	in.threads = visible
	var rs []*ranked
	var idx *graph.SearchIndex
	if c.graph != nil {
		var err error
		if idx, err = c.graph.SearchIndex(ctx); err != nil {
			c.log.Warn().Err(err).Msg("Graph's search index failed; searching without it")
			idx = nil
		}
	}
	starred := func(id int64) bool { return idx != nil && idx.Starred[id] }
	cadence := func(id int64) bool { return idx != nil && idx.Cadence[id] }
	personClose := map[int64]float64{}
	if fq != "" && len(in.types) == 0 {
		if in.includeSelf {
			me, err := c.hubSelfResult(fq)
			if err != nil {
				return nil, err
			}
			if me != nil {
				rs = append(rs, me)
			}
		}
		hits := map[int64]personHit{}
		// Hidden and blocked people never appear in search (people.md "Hide").
		concealed, err := c.Store.ConcealedPersonIDs(ctx)
		if err != nil {
			return nil, err
		}
		offer := func(id int64, h personHit) {
			if h.match <= 0 || concealed[id] {
				return
			}
			if old, ok := hits[id]; !ok || h.better(old) {
				hits[id] = h
			}
		}
		names, err := c.reads.PersonNames(ctx)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			offer(n.ID, personHit{match: nameMatch(people.Fold(n.Name), fq), field: fieldName})
		}
		for _, p := range in.found {
			if in.exactEmail == "" || !in.scoped {
				offer(p.ID, handleHit(p, fq, in.query))
			}
		}
		for id := range in.exactPeople {
			offer(id, personHit{match: matchExact, field: fieldHandle, reason: in.exactEmail})
		}
		photoPeople := map[int64]bool{}
		photoWithoutChat := map[int64]bool{}
		for _, n := range in.photoNames {
			photoPeople[n.PersonID] = true
			if !n.HasChat {
				photoWithoutChat[n.PersonID] = true
			}
			offer(n.PersonID, personHit{match: nameMatch(people.Fold(n.Name), fq), field: fieldHandle, reason: photoSearchReason})
		}
		personThreads := map[int64]*store.Thread{}
		for _, t := range in.threads {
			if t.Kind != "person" || t.PersonID == nil {
				continue
			}
			id := *t.PersonID
			personThreads[id] = t
			if !in.scoped && len(t.ConversationIDs) > 1 {
				for _, title := range t.SearchAliases {
					offer(id, personHit{match: nameMatch(people.Fold(title), fq), field: fieldHandle, reason: title})
				}
			}
		}
		if idx != nil {
			for _, t := range idx.Terms {
				m := nameMatch(people.Fold(t.Term), fq)
				if m == 0 {
					continue
				}
				for _, sp := range t.People {
					offer(sp.ID, personHit{match: m, field: fieldGraph, reason: sp.Reason})
				}
			}
		}
		ids := make([]int64, 0, len(hits))
		for id := range hits {
			if !in.scoped || in.inPersons[id] || photoWithoutChat[id] || len(in.exactPeople[id]) > 0 {
				ids = append(ids, id)
			}
		}
		// Only the best candidates are loaded: the list never shows more.
		sort.Slice(ids, func(i, j int) bool {
			a, b := hits[ids[i]], hits[ids[j]]
			if a.match*a.field != b.match*b.field {
				return a.match*a.field > b.match*b.field
			}
			return ids[i] < ids[j]
		})
		if len(ids) > 3*maxHubResults {
			ids = ids[:3*maxHubResults]
		}
		sums, err := c.peopleReads.Summaries(ctx, ids)
		if err != nil {
			return nil, err
		}
		var list []*people.PersonSummary
		for _, id := range ids {
			if s := sums[id]; s != nil && !s.IsSelf && len(s.Identities) > 0 {
				if !photoOnly(s) || photoPeople[id] {
					if in.scoped && len(in.exactPeople[id]) > 0 {
						s = scopedEmailPerson(s, in.exactPeople[id], in.exactEmail)
					}
					list = append(list, s)
				}
			}
		}
		rows, err := c.peopleRows(list)
		if err != nil {
			return nil, err
		}
		counts, err := c.reads.PersonMessageCounts(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			h := hits[r.ID]
			cl := closeness(closenessIn{tierRank: people.TierRank(r.PersonSummary), messages: counts[r.ID],
				lastTS: r.LastActivityTS, starred: starred(r.ID), hasCadence: cadence(r.ID)}, in.now)
			personClose[r.ID] = cl
			reason := h.reason
			if reason == "" {
				reason = r.Known
				if photoOnly(r.PersonSummary) {
					reason = photoSearchReason
				}
			}
			var chat *store.Thread
			personThread := personThreads[r.ID]
			if !in.scoped && personThread != nil && (len(personThread.ConversationIDs) > 1 || len(r.Identities) > 1) {
				chat, personThread = personThread, nil
			}
			rs = append(rs, &ranked{
				res: &RankedResult{Kind: "person", Score: score("person", h.match, h.field, cl, 0),
					Reason: reason, Person: r, Chat: chat, PersonThread: personThread},
				ts:   r.LastActivityTS,
				name: r.DisplayName,
			})
		}
		// Chats: group and other threads by title; a 1:1 whose person is listed is not repeated.
		var chats []threadTitleHit
		var convIDs []int64
		for _, hit := range in.chats {
			t := hit.thread
			if t.PersonID != nil {
				if _, listed := personClose[*t.PersonID]; listed {
					continue
				}
			}
			chats = append(chats, hit)
			convIDs = append(convIDs, t.ConversationIDs...)
		}
		convCounts, err := c.reads.ConversationMessageCounts(ctx, convIDs)
		if err != nil {
			return nil, err
		}
		for _, hit := range chats {
			t := hit.thread
			n := 0
			for _, id := range t.ConversationIDs {
				n += convCounts[id]
			}
			ci := closenessIn{tierRank: -1, messages: n, lastTS: t.LastActivityTS}
			if t.PersonID != nil {
				ci.tierRank, ci.starred, ci.hasCadence = 0, starred(*t.PersonID), cadence(*t.PersonID)
			}
			rs = append(rs, &ranked{
				res:  &RankedResult{Kind: "chat", Score: score("chat", nameMatchWeight(hit.grade), fieldName, closeness(ci, in.now), 0), Chat: t},
				ts:   t.LastActivityTS,
				name: t.Title,
			})
		}
	}
	// The type chips split into message content types and tracking types.
	var contentTypes, trackTypes []string
	for _, t := range in.types {
		if containsStr(TrackingTypes, t) {
			trackTypes = append(trackTypes, t)
		} else {
			contentTypes = append(contentTypes, t)
		}
	}
	if len(in.types) == 0 || len(contentTypes) > 0 {
		msgIn := in
		msgIn.types = contentTypes
		msgs, err := c.rankedMessages(msgIn, fq, personClose, starred, cadence)
		if err != nil {
			return nil, err
		}
		rs = append(rs, msgs...)
	}
	if len(in.types) == 0 || len(trackTypes) > 0 {
		trks, err := c.rankedTracking(in, fq, trackTypes)
		if err != nil {
			return nil, err
		}
		rs = append(rs, trks...)
	}
	out := rankAll(rs, maxHubResults)
	for _, r := range out {
		if r.Message != nil {
			r.Message.Item, _ = c.reads.GetItem(ctx, r.Message.Ref)
		}
	}
	return out, nil
}

// rankedMessages scores the matching items. With no query (type chips only) they rank by time
// alone and every one of them may show.
func (c *Core) rankedMessages(in hubSearchIn, fq string, personClose map[int64]float64, starred, cadence func(int64) bool) ([]*ranked, error) {
	if fq == "" && len(in.types) == 0 {
		return nil, nil
	}
	q := store.ItemSearch{Query: in.query, Types: in.types, Best: 200, Newest: 100}
	if fq == "" {
		q.Best, q.Newest = maxHubResults, 0
	}
	if in.scoped {
		q.Convs = in.inConvs
		if q.Convs == nil {
			q.Convs = map[int64]bool{}
		}
	}
	hits, err := c.reads.SearchItems(c.ctx, q)
	if err != nil {
		return nil, err
	}
	var convs []int64
	seenConv := map[int64]bool{}
	for _, h := range hits {
		if !seenConv[h.ConversationID] {
			seenConv[h.ConversationID] = true
			convs = append(convs, h.ConversationID)
		}
	}
	counts, err := c.reads.ConversationMessageCounts(c.ctx, convs)
	if err != nil {
		return nil, err
	}
	convClose := map[int64]float64{}
	best := map[int64]*ranked{} // one result per item: its summary or its transcript, the better
	var order []int64
	for _, h := range hits {
		cl, ok := convClose[h.ConversationID]
		if !ok {
			if pc, listed := personClose[h.ThreadPersonID]; listed && h.ThreadPersonID != 0 {
				cl = pc
			} else {
				ci := closenessIn{tierRank: -1, messages: counts[h.ConversationID], lastTS: h.ConvLastTS}
				if h.ThreadPersonID != 0 {
					ci.tierRank, ci.starred, ci.hasCadence = 0, starred(h.ThreadPersonID), cadence(h.ThreadPersonID)
				}
				cl = closeness(ci, in.now)
			}
			convClose[h.ConversationID] = cl
		}
		typ := h.Type
		if h.Transcript {
			typ = store.TypeAudio
		}
		var sc float64
		conv := h.ConversationID
		if fq == "" {
			// Newest first: recency alone, and no per-conversation cap.
			sc, conv = 100*recency(h.TS, in.now), 0
		} else {
			sc = score(typ, textMatch(people.Fold(h.Text), fq), fieldText, cl, recency(h.TS, in.now))
		}
		r := &ranked{
			res: &RankedResult{Kind: "message", Type: typ, Score: sc, ConversationTitle: h.ConvTitle,
				Message: &searchResult{SearchHit: &store.SearchHit{Kind: "item", Ref: h.ItemID, Text: h.Text, Snippet: snippet(h.Text, fq)}}},
			conv: conv,
			ts:   h.TS,
		}
		if old := best[h.ItemID]; old == nil {
			best[h.ItemID] = r
			order = append(order, h.ItemID)
		} else if r.res.Score > old.res.Score {
			best[h.ItemID] = r
		}
	}
	out := make([]*ranked, 0, len(order))
	for _, id := range order {
		out = append(out, best[id])
	}
	return out, nil
}

// hubSelfResult searches names across self groups and offers only the primary profile.
func (c *Core) hubSelfResult(query string) (*ranked, error) {
	ids, err := c.reads.SelfPersonIDs(c.ctx)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	sums, err := c.peopleReads.Summaries(c.ctx, ids)
	if err != nil {
		return nil, err
	}
	primary := sums[ids[0]]
	if primary == nil || !primary.IsSelf {
		return nil, nil
	}

	match := 0.0
	if query == "me" || query == "you" {
		match = matchExact
	} else {
		for _, p := range sums {
			if !p.IsSelf {
				continue
			}
			match = max(match, nameMatch(people.Fold(p.DisplayName), query))
			for _, identity := range p.Identities {
				match = max(match, nameMatch(people.Fold(identity.DisplayName), query))
			}
		}
	}
	if match == 0 {
		return nil, nil
	}
	return &ranked{
		res: &RankedResult{
			Kind: "person", Score: score("person", match, fieldName, 0, 0),
			Reason: "Your profile", Person: &PeopleRow{PersonSummary: primary, Known: "Your profile", Reach: []string{}},
		},
		name: primary.DisplayName,
	}, nil
}

// handleHit rates a person the people search found by something other than their name: another
// identity's name, a username, an email address or a phone number.
const photoSearchReason = "Named in your Google Photos"

func photoOnly(p *people.PersonSummary) bool {
	for _, id := range p.Identities {
		if id.Network != gphotos.Network {
			return false
		}
	}
	return len(p.Identities) > 0
}

func handleHit(p *people.PersonSummary, fq, raw string) personHit {
	best := personHit{}
	try := func(m float64, reason string) {
		h := personHit{match: m, field: fieldHandle, reason: reason}
		if m > 0 && h.better(best) {
			best = h
		}
	}
	digits := digitsOnly(raw)
	hasPhotos := false
	nativeMatch := false
	for _, ii := range p.Identities {
		if ii.Network == gphotos.Network {
			hasPhotos = true
			continue
		}
		nativeMatch = nativeMatch || strings.Contains(strings.ToLower(ii.NativeID), fq)
		net := networkDisplayName(ii.Network)
		if ii.DisplayName != "" && ii.DisplayName != p.DisplayName {
			try(nameMatch(people.Fold(ii.DisplayName), fq), ii.DisplayName+" on "+net)
		}
		if ii.Username != "" {
			try(literalHandleMatch(strings.ToLower(strings.TrimPrefix(ii.Username, "@")), strings.TrimPrefix(fq, "@")), "@"+strings.TrimPrefix(ii.Username, "@")+" on "+net)
		}
		for _, e := range ii.Emails {
			e = strings.ToLower(e)
			switch {
			case e == fq:
				try(matchExact, e)
			case strings.HasPrefix(e, fq):
				try(matchPrefix, e)
			case strings.Contains(e, fq):
				try(matchSubstring, e)
			}
		}
		if len(digits) >= 3 {
			for _, ph := range ii.Phones {
				d := digitsOnly(ph)
				switch {
				case d == digits || strings.HasSuffix(d, digits) && len(digits) >= 7:
					try(matchExact, ph)
				case strings.Contains(d, digits):
					try(matchSubstring, ph)
				}
			}
		}
	}
	if best.match == 0 && (!hasPhotos || nativeMatch) {
		// Found by its native ID or the index in a way no field above shows.
		best = personHit{match: matchSubstring, field: fieldHandle}
	}
	return best
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// snippet is the text around the first matching word, with matching words in brackets, as the
// full-text index's snippets are.
func snippet(text, fq string) string {
	words := strings.Fields(text)
	terms := splitWords(fq)
	if len(words) == 0 || len(terms) == 0 {
		return text
	}
	first := -1
	marked := make([]string, len(words))
	for i, w := range words {
		marked[i] = w
		for _, ww := range splitWords(people.Fold(w)) {
			hit := false
			for _, t := range terms {
				if strings.HasPrefix(ww, t) {
					hit = true
					break
				}
			}
			if hit {
				marked[i] = "[" + w + "]"
				if first < 0 {
					first = i
				}
				break
			}
		}
	}
	if first < 0 {
		first = 0
	}
	from, to := max(0, first-5), min(len(words), first+7)
	s := strings.Join(marked[from:to], " ")
	if from > 0 {
		s = "…" + s
	}
	if to < len(words) {
		s += "…"
	}
	return s
}
