package github

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const summaryMax = 160

var (
	tagRe       = regexp.MustCompile(`<[^>]+>`)
	imageRe     = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	linkRe      = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	emphasisRe  = regexp.MustCompile("(\\*\\*|__|~~|`)")
	headingRe   = regexp.MustCompile(`^#{1,6}\s+`)
	listRe      = regexp.MustCompile(`^([-*+]|\d+[.)])\s+(\[[ xX]\]\s+)?`)
	commentHTML = regexp.MustCompile(`(?s)<!--.*?-->`)
)

// PlainText is a markdown body as one line of plain text: code blocks, quotes, HTML and markup
// dropped, the first lines joined.
func PlainText(body string) string {
	body = commentHTML.ReplaceAllString(body, "")
	var parts []string
	fence := false
	for _, l := range strings.Split(body, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = !fence
			continue
		}
		if fence || t == "" || strings.HasPrefix(t, ">") {
			continue
		}
		t = headingRe.ReplaceAllString(t, "")
		t = listRe.ReplaceAllString(t, "")
		t = imageRe.ReplaceAllString(t, "$1")
		t = linkRe.ReplaceAllString(t, "$1")
		t = tagRe.ReplaceAllString(t, "")
		t = emphasisRe.ReplaceAllString(t, "")
		if t = strings.TrimSpace(t); t != "" {
			parts = append(parts, t)
		}
		if len(strings.Join(parts, " ")) > summaryMax {
			break
		}
	}
	return truncate(strings.Join(parts, " "), summaryMax)
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// Summary is an item's one-line summary (github.md "Sync").
func Summary(p *Payload) string {
	text := PlainText(p.Body)
	switch p.Type {
	case "review":
		label := ReviewLabel(p.ReviewState)
		if text == "" {
			return label
		}
		return label + ": " + text
	case "review_comment":
		if p.Path != "" {
			return truncate(p.Path+": "+text, summaryMax)
		}
	}
	if text == "" {
		return "(no text)"
	}
	return text
}

// ReviewLabel names a review's decision.
func ReviewLabel(state string) string {
	switch state {
	case "APPROVED":
		return "Approved"
	case "CHANGES_REQUESTED":
		return "Changes requested"
	}
	return "Reviewed"
}
