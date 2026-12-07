package tracking

import (
	"encoding/json"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Schema.org markup in HTML emails (tracking.md "Structured markup"): JSON-LD blocks and microdata,
// both read into plain JSON-like maps so one reader handles them.

// maxMarkupItems bounds what one email can yield.
const maxMarkupItems = 64

// Markup extracts the schema.org items of an HTML body: every top-level JSON-LD object (arrays and
// @graph lists flattened) and every top-level microdata item.
func Markup(body string) []map[string]any {
	if body == "" || !strings.Contains(body, "schema.org") {
		return nil
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return nil
	}
	var out []map[string]any
	var walk func(n *html.Node, inItem bool)
	walk = func(n *html.Node, inItem bool) {
		if len(out) >= maxMarkupItems {
			return
		}
		if n.Type == html.ElementNode {
			if n.DataAtom == atom.Script && strings.EqualFold(attr(n, "type"), "application/ld+json") {
				var raw strings.Builder
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.TextNode {
						raw.WriteString(c.Data)
					}
				}
				out = append(out, jsonLD(raw.String())...)
				return
			}
			if hasAttr(n, "itemscope") && !inItem {
				if item := microdataItem(n); item != nil {
					out = append(out, item)
				}
				inItem = true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inItem)
		}
	}
	walk(doc, false)
	if len(out) > maxMarkupItems {
		out = out[:maxMarkupItems]
	}
	return out
}

func jsonLD(raw string) []map[string]any {
	raw = strings.TrimSpace(raw)
	// Some senders wrap the block in an HTML comment or CDATA.
	raw = strings.TrimPrefix(strings.TrimSuffix(raw, "-->"), "<!--")
	raw = strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(raw), "]]>"), "<![CDATA[")
	var v any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &v); err != nil {
		return nil
	}
	var out []map[string]any
	var flat func(v any)
	flat = func(v any) {
		switch t := v.(type) {
		case []any:
			for _, e := range t {
				flat(e)
			}
		case map[string]any:
			if g, ok := t["@graph"]; ok {
				flat(g)
				return
			}
			out = append(out, t)
		}
	}
	flat(v)
	return out
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return true
		}
	}
	return false
}

// microdataItem reads one itemscope element into a map: "@type" from itemtype, each itemprop as a
// value or a nested item. A property seen twice becomes a list.
func microdataItem(n *html.Node) map[string]any {
	item := map[string]any{}
	if t := attr(n, "itemtype"); t != "" {
		item["@type"] = typeName(t)
	}
	var props func(c *html.Node)
	props = func(p *html.Node) {
		for c := p.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			name := attr(c, "itemprop")
			scoped := hasAttr(c, "itemscope")
			if name != "" {
				var v any
				if scoped {
					v = microdataItem(c)
				} else {
					v = microdataValue(c)
				}
				for _, nm := range strings.Fields(name) {
					addProp(item, nm, v)
				}
			}
			if !scoped {
				props(c)
			}
		}
	}
	props(n)
	return item
}

func addProp(item map[string]any, name string, v any) {
	if old, ok := item[name]; ok {
		if list, ok := old.([]any); ok {
			item[name] = append(list, v)
		} else {
			item[name] = []any{old, v}
		}
		return
	}
	item[name] = v
}

func microdataValue(n *html.Node) string {
	if v := attr(n, "content"); v != "" || hasAttr(n, "content") {
		return v
	}
	switch n.DataAtom {
	case atom.A, atom.Link, atom.Area:
		return attr(n, "href")
	case atom.Img, atom.Audio, atom.Video, atom.Source, atom.Iframe, atom.Embed:
		return attr(n, "src")
	case atom.Meta:
		return attr(n, "content")
	case atom.Time:
		if v := attr(n, "datetime"); v != "" {
			return v
		}
	case atom.Data, atom.Meter:
		return attr(n, "value")
	}
	return strings.Join(strings.Fields(nodeText(n)), " ")
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var rec func(*html.Node)
	rec = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			rec(c)
		}
	}
	rec(n)
	return b.String()
}

// typeName is a schema.org type's short name: "http://schema.org/ParcelDelivery" → "ParcelDelivery".
func typeName(t string) string {
	t = strings.TrimSpace(strings.Fields(t + " x")[0])
	if i := strings.LastIndexAny(t, "/#:"); i >= 0 {
		t = t[i+1:]
	}
	return t
}

// Helpers reading the maps.

func types(m map[string]any) []string {
	var out []string
	switch t := m["@type"].(type) {
	case string:
		out = append(out, typeName(t))
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, typeName(s))
			}
		}
	}
	return out
}

func isType(m map[string]any, names ...string) bool {
	for _, t := range types(m) {
		for _, n := range names {
			if t == n {
				return true
			}
		}
	}
	return false
}

// obj is the first object under a key (or the key's string as a name).
func obj(m map[string]any, key string) map[string]any {
	switch v := m[key].(type) {
	case map[string]any:
		return v
	case []any:
		for _, e := range v {
			if o, ok := e.(map[string]any); ok {
				return o
			}
		}
	case string:
		if v != "" {
			return map[string]any{"name": v}
		}
	}
	return nil
}

// objs is every object under a key.
func objs(m map[string]any, key string) []map[string]any {
	switch v := m[key].(type) {
	case map[string]any:
		return []map[string]any{v}
	case []any:
		var out []map[string]any
		for _, e := range v {
			if o, ok := e.(map[string]any); ok {
				out = append(out, o)
			}
		}
		return out
	}
	return nil
}

// str is a key's text: a string, a number, or the name of an object.
func str(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case map[string]any:
			if s := str(v, "name", "@id", "value"); s != "" {
				return s
			}
		case []any:
			for _, e := range v {
				if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
				if o, ok := e.(map[string]any); ok {
					if s := str(o, "name"); s != "" {
						return s
					}
				}
			}
		}
	}
	return ""
}
