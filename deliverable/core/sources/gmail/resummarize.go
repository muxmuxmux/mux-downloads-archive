package gmail

import (
	"context"
	"encoding/json"
	"regexp"

	"most/core/store"
)

var markupRe = regexp.MustCompile(tagRe.String() + `|&(#\d+|#x[0-9a-fA-F]+|[a-zA-Z]+);`)

// Resummarize rewrites the summary and stripped text of stored emails whose summary still holds
// markup or bracketed <https://…> links and <name@host> addresses (email.md, Rendering): from the raw MIME when readRaw has it, otherwise by cleaning the
// stored text. It returns how many emails changed.
func Resummarize(ctx context.Context, st *store.Store, readRaw func(blobRef string) ([]byte, error)) (int, error) {
	rows, err := st.DB.QueryContext(ctx, `SELECT id FROM most_item WHERE kind = 'email' AND (summary LIKE '%<%' OR summary LIKE '%&%;%')`)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	changed := 0
	for _, id := range ids {
		it, err := st.GetItem(ctx, id)
		if err != nil || it == nil || !(markupRe.MatchString(it.Summary) || bracketedRe.MatchString(it.Summary)) {
			continue
		}
		p, err := DecodePayload(it.Payload)
		if err != nil {
			continue
		}
		text, quoted := CleanText(p.Text), CleanText(p.Quoted)
		if it.BlobRef != "" && readRaw != nil {
			if raw, rerr := readRaw(it.BlobRef); rerr == nil {
				if parsed, perr := Parse(raw); perr == nil {
					text, quoted = Strip(parsed.PlainText, parsed.HTML)
				}
			}
		}
		if text == "" {
			text = CleanText(it.Summary)
		}
		p.Text, p.Quoted = text, quoted
		raw, err := json.Marshal(p)
		if err != nil {
			return changed, err
		}
		summary := EmailSummary(p.Subject, text)
		if err = st.UpdateItemContent(ctx, it.ID, summary, raw, ""); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}
