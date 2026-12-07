package store

import (
	"context"
	"strings"
	"unicode"
)

// EmailQuery finds stored email for tools that search on the user's behalf (mux-ai.md "Tools and
// approvals"). Every field is optional; an empty query lists the newest email.
type EmailQuery struct {
	// Words are matched in the subject, the whole body text, and the sender's and recipients'
	// names and addresses.
	// Every word must match; when none matches, Search retries with any word.
	Words string
	// From matches the sender's address, the sender's name or the name of their person.
	From string
	// To matches a To or Cc recipient's address, name or person name.
	To string
	// Subject matches within the subject.
	Subject    string
	AccountIDs []string
	SinceTS    int64 // inclusive, unix ms
	UntilTS    int64 // exclusive, unix ms
	// BeforeTS and BeforeID continue a page (keyset, newest first).
	BeforeTS, BeforeID int64
	Limit              int
}

// EmailHits are matching email item IDs, newest first.
type EmailHits struct {
	IDs []int64
	// AnyWord is set when no email matched every word, so the hits match some of them.
	AnyWord bool
}

// bodyScanWindow bounds how many of the newest emails (after the other filters) have their whole
// body text scanned for words. Words in subjects and the first part of every body are found in
// all mail through the full-text index.
const bodyScanWindow = 5000

// emailStopWords are words people put in requests that never help find a message.
var emailStopWords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "of": true, "to": true, "in": true,
	"on": true, "at": true, "for": true, "from": true, "by": true, "with": true, "about": true,
	"is": true, "are": true, "was": true, "my": true, "me": true, "i": true, "it": true, "that": true,
	"this": true, "any": true, "all": true, "email": true, "emails": true, "mail": true, "mails": true,
	"message": true, "messages": true, "find": true, "search": true, "show": true, "latest": true,
	"last": true, "recent": true, "please": true,
}

// EmailWords splits a free-text query into the words worth matching: lowercased, punctuation
// trimmed (addresses keep their @ and dots), stop words dropped.
func EmailWords(q string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.Fields(strings.ToLower(q)) {
		f = strings.TrimFunc(f, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '@' && r != '.' && r != '_' && r != '-' && r != '+'
		})
		f = strings.Trim(f, ".-")
		if f == "" || emailStopWords[f] || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

func likeArg(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(strings.ToLower(strings.TrimSpace(s))) + "%"
}

// SearchEmail runs an EmailQuery.
func (s *Store) SearchEmail(ctx context.Context, q EmailQuery) (EmailHits, error) {
	if q.Limit <= 0 {
		q.Limit = 20
	}
	words := EmailWords(q.Words)
	ids, err := s.searchEmail(ctx, q, words, true)
	if err != nil || len(ids) > 0 || len(words) < 2 {
		return EmailHits{IDs: ids}, err
	}
	ids, err = s.searchEmail(ctx, q, words, false)
	return EmailHits{IDs: ids, AnyWord: len(ids) > 0}, err
}

// personLike matches an identity by address, name or the name of its person.
const personLike = `(lower(i.native_id) LIKE ? ESCAPE '\' OR lower(i.display_name) LIKE ? ESCAPE '\'
	OR EXISTS (SELECT 1 FROM most_person_identity pi JOIN most_person p ON p.id = pi.person_id
		WHERE pi.identity_id = i.id AND lower(p.display_name) LIKE ? ESCAPE '\'))`

func (s *Store) searchEmail(ctx context.Context, q EmailQuery, words []string, all bool) ([]int64, error) {
	var where []string
	var args []any
	add := func(cond string, a ...any) { where = append(where, cond); args = append(args, a...) }
	add(`it.kind = 'email' AND it.relation_type = ''`)
	if len(q.AccountIDs) > 0 {
		add(`it.account_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(q.AccountIDs)), ",")+`)`, anySlice(q.AccountIDs)...)
	}
	if q.SinceTS > 0 {
		add(`it.ts >= ?`, q.SinceTS)
	}
	if q.UntilTS > 0 {
		add(`it.ts < ?`, q.UntilTS)
	}
	if q.BeforeTS > 0 {
		add(`(it.ts < ? OR (it.ts = ? AND it.id < ?))`, q.BeforeTS, q.BeforeTS, q.BeforeID)
	}
	if f := strings.TrimSpace(q.From); f != "" {
		l := likeArg(f)
		// The sender identity is indexed; the payload is read only for mail stored without one.
		add(`(EXISTS (SELECT 1 FROM most_identity i WHERE i.id = it.sender_identity_id AND `+personLike+`)
			OR (it.sender_identity_id IS NULL AND (
				lower(COALESCE(json_extract(it.payload, '$.from.addr'), '')) LIKE ? ESCAPE '\'
				OR lower(COALESCE(json_extract(it.payload, '$.from.name'), '')) LIKE ? ESCAPE '\')))`, l, l, l, l, l)
	}
	if t := strings.TrimSpace(q.To); t != "" {
		l := likeArg(t)
		add(`EXISTS (SELECT 1 FROM most_item_identity ii JOIN most_identity i ON i.id = ii.identity_id
			WHERE ii.item_id = it.id AND ii.role IN ('to', 'cc') AND `+personLike+`)`, l, l, l)
	}
	if sub := strings.TrimSpace(q.Subject); sub != "" {
		add(`lower(COALESCE(json_extract(it.payload, '$.subject'), it.summary)) LIKE ? ESCAPE '\'`, likeArg(sub))
	}
	base := strings.Join(where, " AND ")
	baseArgs := append([]any(nil), args...)

	if len(words) > 0 {
		// A word matches the indexed summary (subject and first part of the body) in all mail,
		// or the whole body and the sender within the newest window.
		var conds []string
		var wargs []any
		for _, w := range words {
			l := likeArg(w)
			conds = append(conds, `(lower(it.summary) LIKE ? ESCAPE '\'
				OR EXISTS (SELECT 1 FROM most_identity i WHERE i.id = it.sender_identity_id AND `+personLike+`)
				OR EXISTS (SELECT 1 FROM most_item_identity ii JOIN most_identity i ON i.id = ii.identity_id
					WHERE ii.item_id = it.id AND ii.role IN ('to', 'cc') AND `+personLike+`)
				OR (it.id IN (SELECT id FROM recent) AND lower(COALESCE(json_extract(it.payload, '$.text'), '')) LIKE ? ESCAPE '\'))`)
			wargs = append(wargs, l, l, l, l, l, l, l, l)
		}
		join := " AND "
		if !all {
			join = " OR "
		}
		where = append(where, "("+strings.Join(conds, join)+")")
		args = append(args, wargs...)
	}
	query := `WITH recent(id) AS (SELECT it.id FROM most_item it WHERE ` + base + ` ORDER BY it.ts DESC, it.id DESC LIMIT ?)
		SELECT it.id FROM most_item it WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY it.ts DESC, it.id DESC LIMIT ?`
	allArgs := append(append(append([]any(nil), baseArgs...), bodyScanWindow), args...)
	allArgs = append(allArgs, q.Limit)
	rows, err := s.DB.QueryContext(ctx, query, allArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func anySlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}
