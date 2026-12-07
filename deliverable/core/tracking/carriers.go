package tracking

import (
	"net/url"
	"regexp"
	"strings"
)

// Carrier is a parcel carrier (tracking.md "Known senders without markup").
type Carrier struct {
	ID      string
	Name    string
	Domains []string
	// URL is the public tracking page with %s for the number (tracking.md "Status card").
	URL string
	// Words name it in text.
	Words []string
}

// Carriers are the carriers `most` recognises.
var Carriers = []Carrier{
	{ID: "ups", Name: "UPS", Domains: []string{"ups.com"}, URL: "https://www.ups.com/track?tracknum=%s", Words: []string{"ups"}},
	{ID: "fedex", Name: "FedEx", Domains: []string{"fedex.com"}, URL: "https://www.fedex.com/wtrk/track/?trknbr=%s", Words: []string{"fedex", "fed ex"}},
	{ID: "usps", Name: "USPS", Domains: []string{"usps.com", "usps.gov"}, URL: "https://tools.usps.com/go/TrackConfirmAction?tLabels=%s", Words: []string{"usps", "postal service"}},
	{ID: "canadapost", Name: "Canada Post", Domains: []string{"canadapost.ca", "canadapost-postescanada.ca", "postescanada.ca"},
		URL: "https://www.canadapost-postescanada.ca/track-reperage/en#/details/%s", Words: []string{"canada post", "postes canada"}},
	{ID: "purolator", Name: "Purolator", Domains: []string{"purolator.com"}, URL: "https://www.purolator.com/en/shipping/tracker?pin=%s", Words: []string{"purolator"}},
	{ID: "dhl", Name: "DHL", Domains: []string{"dhl.com", "dhl.ca", "dhl.de", "dhl.co.uk"},
		URL: "https://www.dhl.com/global-en/home/tracking/tracking-express.html?submit=1&tracking-id=%s", Words: []string{"dhl"}},
	{ID: "amazon", Name: "Amazon Logistics", URL: "https://track.amazon.com/tracking/%s", Words: []string{"amazon"}},
	{ID: "cainiao", Name: "Cainiao", Domains: []string{"cainiao.com"}, URL: "https://global.cainiao.com/newDetail.htm?mailNoList=%s", Words: []string{"cainiao"}},
	{ID: "yunexpress", Name: "YunExpress", Domains: []string{"yunexpress.com"}, URL: "https://www.yuntrack.com/parcelTracking?id=%s", Words: []string{"yunexpress", "yun express"}},
	{ID: "4px", Name: "4PX", Domains: []string{"4px.com"}, URL: "https://track.4px.com/#/result/0/%s", Words: []string{"4px"}},
	{ID: "yanwen", Name: "Yanwen", Domains: []string{"yw56.com.cn"}, URL: "https://track.yw56.com.cn/en/querydel?nums=%s", Words: []string{"yanwen"}},
}

// CarrierByID returns a carrier, or nil.
func CarrierByID(id string) *Carrier {
	for i := range Carriers {
		if Carriers[i].ID == id {
			return &Carriers[i]
		}
	}
	return nil
}

// CarrierByName finds a carrier by a name such as markup gives ("United Parcel Service", "FedEx").
func CarrierByName(name string) *Carrier {
	n := strings.ToLower(name)
	switch {
	case n == "":
		return nil
	case strings.Contains(n, "united parcel"):
		return CarrierByID("ups")
	case strings.Contains(n, "postal service"):
		return CarrierByID("usps")
	}
	for i := range Carriers {
		c := &Carriers[i]
		if strings.EqualFold(c.Name, name) || strings.EqualFold(c.ID, name) {
			return c
		}
		for _, w := range c.Words {
			if containsWord(n, w) {
				return c
			}
		}
	}
	return nil
}

// TrackURL is the carrier's public tracking page for a number, or "".
func TrackURL(carrier, number string) string {
	c := CarrierByID(carrier)
	if c == nil || c.URL == "" || number == "" {
		return ""
	}
	return strings.Replace(c.URL, "%s", url.QueryEscape(normNumber(number)), 1)
}

// carrierOfDomain names the carrier that sends from a domain.
func carrierOfDomain(domain string) *Carrier {
	for i := range Carriers {
		for _, d := range Carriers[i].Domains {
			if domainIs(domain, d) {
				return &Carriers[i]
			}
		}
	}
	return nil
}

// domainIs reports whether host is d or a subdomain of it.
func domainIs(host, d string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == d || strings.HasSuffix(host, "."+d)
}

// numberPattern is one tracking-number pattern.
type numberPattern struct {
	carrier string
	re      *regexp.Regexp
	// needs is whether the carrier must be named in the message, with a tracking word nearby,
	// unless the check digit holds.
	needs bool
	check func(string) bool
}

var numberPatterns = []numberPattern{
	{carrier: "ups", re: regexp.MustCompile(`\b1Z[0-9A-Z]{16}\b`)},
	{carrier: "amazon", re: regexp.MustCompile(`\bTB[ACM][0-9]{12}\b`)},
	{carrier: "dhl", re: regexp.MustCompile(`\bJJD[0-9]{18}\b`)},
	// Long-haul numbers of cross-border shops (shopping.md "Stores").
	{carrier: "cainiao", re: regexp.MustCompile(`\bLP[0-9]{14}\b`)},
	{carrier: "yunexpress", re: regexp.MustCompile(`\bYT[0-9]{16}\b`)},
	{carrier: "4px", re: regexp.MustCompile(`\b4PX[0-9]{11,15}(?:CN)?\b`)},
	{carrier: "dhl", re: regexp.MustCompile(`\bGM[0-9]{16,18}\b`), needs: true},
	// UPU S10: two letters, 8 digits and a check digit, the country.
	{carrier: "s10", re: regexp.MustCompile(`\b[A-Z]{2}[0-9]{9}[A-Z]{2}\b`), check: s10Valid},
	{carrier: "usps", re: regexp.MustCompile(`\b9[1-5][0-9]{18,20}\b`), needs: true, check: uspsValid},
	{carrier: "canadapost", re: regexp.MustCompile(`\b[0-9]{16}\b`), needs: true},
	{carrier: "fedex", re: regexp.MustCompile(`\b[0-9]{12}\b|\b[0-9]{15}\b`), needs: true},
	{carrier: "purolator", re: regexp.MustCompile(`\b[0-9]{12}\b|\b[A-Z]{3}[0-9]{9}\b`), needs: true},
	{carrier: "dhl", re: regexp.MustCompile(`\b[0-9]{10}\b`), needs: true},
}

// spacedNumberRe finds numbers written in groups ("1Z 999 AA1 01 2345 6784", "7489 1234 5678").
var spacedNumberRe = regexp.MustCompile(`\b1Z(?:[ \x{00a0}]?[0-9A-Z]){16}\b|\b(?:[A-Z]{2,3}[ \x{00a0}]?)?\d{2,6}(?:[ \x{00a0}]\d{2,6}){2,7}(?:[ \x{00a0}]?[A-Z]{2})?\b`)

var trackWordRe = regexp.MustCompile(`(?i)track|pin\b|waybill|shipment|parcel|package|colis|suivi|numéro`)

// findParcels finds tracking numbers in text. carrierHint is the carrier the sender is.
func findParcels(text string, carrierHint string) []Parcel {
	upper := strings.ToUpper(text)
	lower := strings.ToLower(text)
	// Numbers written in groups are read joined, at the same place.
	joined := spacedNumberRe.ReplaceAllStringFunc(upper, func(s string) string {
		j := strings.NewReplacer(" ", "", " ", "").Replace(s)
		return j + strings.Repeat(" ", len(s)-len(j))
	})
	named := map[string]bool{}
	for _, c := range Carriers {
		for _, w := range c.Words {
			if containsWord(lower, w) {
				named[c.ID] = true
			}
		}
	}
	if carrierHint != "" {
		named[carrierHint] = true
	}
	var out []Parcel
	seen := map[string]bool{}
	for _, src := range []string{upper, joined} {
		for _, p := range numberPatterns {
			for _, loc := range p.re.FindAllStringIndex(src, -1) {
				n := src[loc[0]:loc[1]]
				if seen[n] {
					continue
				}
				carrier := p.carrier
				if carrier == "s10" {
					if !s10Valid(n) {
						continue
					}
					switch n[11:] {
					case "US":
						carrier = "usps"
					case "CA":
						carrier = "canadapost"
					case "YP":
						carrier = "yanwen"
					default:
						carrier = ""
						for id := range named {
							if id != "amazon" {
								carrier = id
							}
						}
					}
				} else if p.needs {
					near := trackWordRe.MatchString(window(src, loc[0], loc[1], 80))
					checked := p.check != nil && p.check(n)
					if !near || !(named[carrier] || checked) {
						continue
					}
					if allSame(n) || looksLikePhoneOrDate(window(src, loc[0], loc[1], 12)) {
						continue
					}
				}
				seen[n] = true
				out = append(out, Parcel{Carrier: carrier, Number: n})
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

func window(s string, a, b, n int) string {
	a = max(0, a-n)
	b = min(len(s), b+n)
	return s[a:b]
}

func allSame(s string) bool {
	for i := 1; i < len(s); i++ {
		if s[i] != s[0] {
			return false
		}
	}
	return true
}

var phoneish = regexp.MustCompile(`(?i)tel|phone|call|fax|order|invoice|account|\+1`)

func looksLikePhoneOrDate(around string) bool { return phoneish.MatchString(around) }

// s10Valid checks a UPU S10 number's check digit.
func s10Valid(n string) bool {
	if len(n) != 13 {
		return false
	}
	w := []int{8, 6, 4, 2, 3, 5, 9, 7}
	sum := 0
	for i := 0; i < 8; i++ {
		d := n[2+i]
		if d < '0' || d > '9' {
			return false
		}
		sum += int(d-'0') * w[i]
	}
	c := 11 - sum%11
	switch c {
	case 10:
		c = 0
	case 11:
		c = 5
	}
	return int(n[10]-'0') == c
}

// uspsValid checks a USPS IMpb number's mod-10 check digit.
func uspsValid(n string) bool {
	sum := 0
	weight := 3
	for i := len(n) - 2; i >= 0; i-- {
		d := n[i]
		if d < '0' || d > '9' {
			return false
		}
		sum += int(d-'0') * weight
		weight = 4 - weight
	}
	return int(n[len(n)-1]-'0') == (10-sum%10)%10
}

// containsWord reports whether w occurs in s (both lower case) on word boundaries.
func containsWord(s, w string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], w)
		if j < 0 {
			return false
		}
		a := i + j
		b := a + len(w)
		if (a == 0 || !isWordByte(s[a-1])) && (b == len(s) || !isWordByte(s[b])) {
			return true
		}
		i = a + 1
	}
}

func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// Store is a shop known by its sending domains.
type Store struct {
	Key     string
	Name    string
	Domains []string
}

// Stores are the shops recognised by domain.
var Stores = []Store{
	{Key: "amazon", Name: "Amazon", Domains: []string{"amazon.com", "amazon.ca", "amazon.co.uk", "amazon.de", "amazon.fr", "amazon.it", "amazon.es", "amazon.nl", "amazon.com.mx", "amazon.com.au", "amazon.co.jp", "amazon.in"}},
	{Key: "walmart", Name: "Walmart", Domains: []string{"walmart.com", "walmart.ca"}},
}

func storeOfDomain(domain string) *Store {
	for i := range Stores {
		for _, d := range Stores[i].Domains {
			if domainIs(domain, d) {
				return &Stores[i]
			}
		}
	}
	return nil
}

// RegistrableDomain is a host's registrable part: "shop.example.co.uk" → "example.co.uk".
func RegistrableDomain(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return host
	}
	n := 2
	if sl := parts[len(parts)-2]; len(sl) <= 3 && (sl == "co" || sl == "com" || sl == "net" || sl == "org" || sl == "ac" || sl == "gov") {
		n = 3
	}
	return strings.Join(parts[len(parts)-n:], ".")
}

// senderStoreKey is the store key of a sender that is no known store: its domain's name part, or,
// for a platform that sends for many shops (Shopify), the shop's name, so two shops' "#1001" differ.
func senderStoreKey(fromName, domain string) string {
	switch RegistrableDomain(strings.ToLower(domain)) {
	case "shopifyemail.com", "myshopify.com", "shopify.com":
		if k := foldKey(cleanSender(fromName, domain)); k != "" {
			return k
		}
	}
	return domainLabel(domain)
}

// domainLabel is a domain's name part: "example" of "mail.example.co.uk".
func domainLabel(domain string) string {
	r := RegistrableDomain(domain)
	return strings.SplitN(r, ".", 2)[0]
}
