package tracking

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Shopping (shopping.md): orders, returns and refunds, payments, price watches and marketplace
// listing conversations, from the stores' emails.

// Shopping kinds.
const (
	KindOrder      = "order"
	KindPriceWatch = "pricewatch"
	KindListing    = "listing"
)

// Shopping types, for the rail and search (shopping.md "Sidebar and search").
const (
	TypeOrders      = "orders"
	TypeReturns     = "returns"
	TypePriceWatch  = "pricewatch"
	TypeMarketplace = "marketplace"
)

// Order statuses beyond the delivery stages.
const (
	ReturnStarted  = "return_started"
	ReturnLabel    = "return_label"
	ReturnReceived = "return_received"
	Refunded       = "refunded"
	Replacement    = "replacement"
	PriceDropped   = "price_drop"
)

// orderRanks order an order's statuses: later ones win, a cancellation stands until a refund.
var orderRanks = map[string]int{StageOrdered: 1, StageShipped: 2, StageInTransit: 2, StageOutForDelivery: 3, StagePickup: 3, StageDelivered: 4,
	StatusCancelled: 5, ReturnStarted: 6, ReturnLabel: 7, ReturnReceived: 8, Replacement: 8, Refunded: 9}

// ReturnOpen reports an order whose return is under way: started, labelled or received, not yet refunded.
func ReturnOpen(status string) bool {
	return status == ReturnStarted || status == ReturnLabel || status == ReturnReceived
}

// TypeOfStatus is a tracked item's type, its status included: an order with an open return is a return.
func TypeOfStatus(kind, status string) string {
	if kind == KindOrder && ReturnOpen(status) {
		return TypeReturns
	}
	return TypeOf(kind)
}

// OrderItem is one line of an order.
type OrderItem struct {
	Name string `json:"name"`
	Qty  int    `json:"qty,omitempty"`
}

// ShopStore is a shop or service known by its sending domains, with what it is.
type ShopStore struct {
	Key, Name string
	Domains   []string
	// Food marks food and grocery delivery: short-lived orders.
	Food bool
	// ReturnDays is the shop's usual return window from delivery, an estimate ([unverified]).
	ReturnDays int
	// Payment marks a payment service whose receipts name another merchant.
	Payment bool
}

// ShopStores are the shops recognised by domain (shopping.md "Stores").
var ShopStores = []ShopStore{
	{Key: "amazon", Name: "Amazon", Domains: []string{"amazon.com", "amazon.ca", "amazon.co.uk", "amazon.de", "amazon.fr", "amazon.com.mx"}, ReturnDays: 30},
	{Key: "walmart", Name: "Walmart", Domains: []string{"walmart.com", "walmart.ca"}, ReturnDays: 90},
	{Key: "costco", Name: "Costco", Domains: []string{"costco.com", "costco.ca"}, ReturnDays: 90},
	{Key: "bestbuy", Name: "Best Buy", Domains: []string{"bestbuy.com", "bestbuy.ca"}, ReturnDays: 15},
	{Key: "target", Name: "Target", Domains: []string{"target.com"}, ReturnDays: 90},
	{Key: "canadiantire", Name: "Canadian Tire", Domains: []string{"canadiantire.ca"}, ReturnDays: 90},
	{Key: "ikea", Name: "IKEA", Domains: []string{"ikea.com", "ikea.ca"}, ReturnDays: 365},
	{Key: "ebay", Name: "eBay", Domains: []string{"ebay.com", "ebay.ca"}},
	{Key: "etsy", Name: "Etsy", Domains: []string{"etsy.com"}},
	{Key: "aliexpress", Name: "AliExpress", Domains: []string{"aliexpress.com", "aliexpress.us", "aliexpress.ru"}},
	{Key: "temu", Name: "Temu", Domains: []string{"temu.com"}},
	{Key: "shein", Name: "Shein", Domains: []string{"shein.com", "sheinemail.com"}},
	{Key: "vinted", Name: "Vinted", Domains: []string{"vinted.com", "vinted.ca"}},
	{Key: "poshmark", Name: "Poshmark", Domains: []string{"poshmark.com", "poshmark.ca"}},
	{Key: "instacart", Name: "Instacart", Domains: []string{"instacart.com", "instacart.ca"}, Food: true},
	{Key: "doordash", Name: "DoorDash", Domains: []string{"doordash.com"}, Food: true},
	{Key: "skipthedishes", Name: "SkipTheDishes", Domains: []string{"skipthedishes.com"}, Food: true},
	{Key: "paypal", Name: "PayPal", Domains: []string{"paypal.com", "paypal.ca"}, Payment: true},
	{Key: "klarna", Name: "Klarna", Domains: []string{"klarna.com"}, Payment: true},
}

func shopOfDomain(domain string) *ShopStore {
	for i := range ShopStores {
		for _, d := range ShopStores[i].Domains {
			if domainIs(domain, d) {
				return &ShopStores[i]
			}
		}
	}
	return nil
}

// ShopByKey finds a shop by its key.
func ShopByKey(key string) *ShopStore {
	for i := range ShopStores {
		if ShopStores[i].Key == key {
			return &ShopStores[i]
		}
	}
	return nil
}

var ikeaEstimateRe = regexp.MustCompile(`(?im)^[\p{Zs}\t]*estimated delivery date[\p{Zs}\t]*:[\p{Zs}\t]*` +
	`(?:\r?\n[\p{Zs}\t]*)?([^\r\n]{1,64})\r?` +
	`(?:\n[\p{Zs}\t]*([0-9]{1,2}:[0-9]{2})[\p{Zs}\t]*[-–—][\p{Zs}\t]*([0-9]{1,2}:[0-9]{2})[\p{Zs}\t]*\r?)?$`)

// Checkout instructions can describe collection even when this order ships by truck.
var ikeaCollectionInstructionsRe = regexp.MustCompile(`(?i)\bclick[ \t]*(?:&|and)[ \t]*collect\b[^\r\n]{0,96}?\bplease wait\b` +
	`[^\r\n]{0,144}?(?:\r?\n[^\r\n]{0,144}?)?\b(?:ready for pick[ -]?up|ready to pick up|available for pick[ -]?up)\b`)

var (
	totalRe      = regexp.MustCompile(`(?i)\b(?:order total|grand total|total charged|amount paid|total paid|you paid|total)\b\s*(?:\([^)]*\))?\s*:?\s*((?:CA|US|C|A)?\$|€|£|CAD|USD|EUR|GBP)\s?(\d{1,3}(?:[ ,]\d{3})*[.,]\d{2})`)
	refundAmtRe  = regexp.MustCompile(`(?i)\brefund(?:ed)?\b[^\n]{0,30}?((?:CA|US|C|A)?\$|€|£)\s?(\d{1,3}(?:,\d{3})*\.\d{2})|((?:CA|US|C|A)?\$|€|£)\s?(\d{1,3}(?:,\d{3})*\.\d{2})\s+(?:has been |was |will be )?refunded`)
	qtyItemRe    = regexp.MustCompile(`(?im)^\s*([^\n]{3,80}?)\s*[×x]\s*(\d{1,3})\s*$`)
	itemQtyRe    = regexp.MustCompile(`(?im)^\s*([A-Za-z][^\n]{2,80})\n\s*(?:qty|quantity)\s*:?\s*(\d{1,3})\b`)
	returnByRe   = regexp.MustCompile(`(?i)\b(?:return by|returnable until|eligible for (?:a )?return (?:until|through)|return window (?:closes|ends)(?: on)?|drop(?:[- ]off)? (?:it )?by)\b\s*:?\s*([^\n.]{3,40})`)
	goodsRe      = regexp.MustCompile(`(?i)\bshipping\b|\bship(ped)? to\b|\bshipped\b|\bdelivery address\b|\btrack(ing)? (your )?(package|parcel|shipment|order)\b|\btracking number\b|\bready for pick ?-?up\b|\bin-store pick ?-?up\b|\bcurbside\b`)
	siteURLRe    = regexp.MustCompile(`https://[a-z0-9.]*(?:kijiji\.ca|craigslist\.org)/[^\s"'<>]+`)
	shopifyRe    = regexp.MustCompile(`(?i)cdn\.shopify\.com|shopifycdn|myshopify\.com|/orders/[0-9a-f]{20,}|checkout\.shopify\.com`)
	shopifyNumRe = regexp.MustCompile(`(?i)\border\s*#\s?([A-Z]{0,4}\d{3,10})\b`)
	paymentToRe  = regexp.MustCompile(`(?i)\b(?:receipt for your payment to|you(?:'ve| have) (?:sent a )?paid|payment to|you paid|purchase (?:at|from)|your purchase with)\s+([A-Z][^\n,.]{1,50}?)(?:\s+(?:for|on|\$|CA\$)|[,.]|\n|$)`)
	txIDRe       = regexp.MustCompile(`(?i)\btransaction id\s*:?\s*([A-Z0-9]{10,20})\b`)
	priceDropRe  = regexp.MustCompile(`(?i)\bprice (?:drop|alert|decrease)|dropped to|is now\b`)
	asinRe       = regexp.MustCompile(`\b(B0[0-9A-Z]{8})\b`)
	productRe    = regexp.MustCompile(`(?i)(?:price (?:drop|alert)(?: for)?|price of)\s*:?\s*[“"]?([^\n“”"]{3,80}?)[”"]?\s*(?:\n|has|is|dropped|$)`)
	nowPriceRe   = regexp.MustCompile(`(?i)\b(?:now|current price|dropped to|price is now)\b\s*:?\s*((?:CA|US|C|A)?\$|€|£)\s?(\d{1,6}[.,]\d{2})`)
	adIDRe       = regexp.MustCompile(`(?i)\b(?:ad id|ad #|posting id|post id)\s*:?\s*#?(\d{6,12})\b|/(\d{8,12})(?:\b|$)`)
	replyAboutRe = regexp.MustCompile(`(?i)\b(?:re|reply to your ad|new reply|message about|regarding)\s*:?\s*[“"]?([^\n“”"]{3,80}?)[”"]?\s*(?:\n|$)`)
	sellerMsgRe  = regexp.MustCompile(`(?i)\b(?:message from (?:the )?seller|sent you a message|new message from|you have a new message|buyer-seller|seller has (?:sent|replied))\b`)
)

// orderStage reads an order email's status.
func orderStage(text string) string {
	l := strings.ToLower(text)
	has := func(ws ...string) bool {
		for _, w := range ws {
			if strings.Contains(l, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("has been refunded", "refund has been issued", "refund issued", "we've refunded", "we have refunded", "refund processed",
		"your refund", "refund of"):
		return Refunded
	case has("replacement order", "replacement has", "sending a replacement"):
		return Replacement
	case has("received your return", "return received", "return has been received", "we've got your return"):
		return ReturnReceived
	case has("return label", "drop off by", "drop-off by", "dropoff by", "qr code for your return", "print your label"):
		return ReturnLabel
	case has("return request", "return started", "return has been created", "return has been initiated", "return has been submitted",
		"return authorization", "you started a return", "your return is", "return confirmation"):
		return ReturnStarted
	case has("has been cancelled", "has been canceled", "order cancelled", "order canceled", "cancellation confirmed", "was cancelled"):
		return StatusCancelled
	case has("order") && has(" is confirmed", " has been confirmed", " was confirmed"):
		return StageOrdered // "Your Example.ca order 1180012345 is confirmed!"
	}
	return stageOfText(text)
}

// money normalises a currency and amount: "CA$23.45", "€12.00".
func money(cur, amount string) string {
	if cur == "C$" {
		cur = "CA$"
	}
	amount = strings.ReplaceAll(amount, " ", "")
	if strings.Count(amount, ",") == 1 && !strings.Contains(amount, ".") && len(amount) > 3 && amount[len(amount)-3] == ',' {
		amount = strings.Replace(amount, ",", ".", 1) // 12,50 €
	}
	amount = strings.ReplaceAll(amount, ",", "")
	return cur + amount
}

// orderRules finds an order in a store's email (shopping.md "Orders").
func orderRules(in *Input) []Finding {
	if !isEmail(in) {
		return nil
	}
	domain := strings.ToLower(in.Domain)
	if domain == "" {
		if _, d, ok := strings.Cut(strings.ToLower(in.From), "@"); ok {
			domain = d
		}
	}
	if carrierOfDomain(domain) != nil || airlineOfDomain(domain) != nil || rideOfDomain(domain) != nil && !strings.Contains(strings.ToLower(in.Subject+in.Text), "eats") {
		return nil
	}
	text := in.Subject + "\n" + in.Text
	shop := shopOfDomain(domain)
	shopify := shop == nil && in.HTML != "" && shopifyRe.MatchString(in.HTML)
	uberEats := domainIs(domain, "uber.com") && strings.Contains(strings.ToLower(text), "uber eats")
	if uberEats {
		shop = &ShopStore{Key: "ubereats", Name: "Uber Eats", Food: true}
	}
	if shop != nil && shop.Payment {
		return paymentRules(in, shop)
	}
	f := Finding{Method: MethodRules}
	f.Kind = KindOrder
	switch {
	case shop != nil:
		f.Store, f.StoreKey = shop.Name, shop.Key
		f.Food = shop.Food
	case in.Domain != "" && !freeMail(domain):
		f.Store, f.StoreKey = cleanSender(in.FromName, in.Domain), senderStoreKey(in.FromName, in.Domain)
	default:
		return nil
	}
	// The order number: Amazon's form, a Shopify "Order #1001", or the generic forms.
	if m := amazonOrderRe.FindStringSubmatch(text); m != nil && (shop == nil || shop.Key == "amazon") {
		f.Order = m[1]
		if f.StoreKey == "" {
			f.Store, f.StoreKey = "Amazon", "amazon"
		}
	} else if m := shopifyNumRe.FindStringSubmatch(text); m != nil && (shopify || shop == nil) {
		f.Order = m[1]
	} else if m := orderNumRe.FindStringSubmatch(text); m != nil && hasDigit(m[1]) {
		f.Order = m[1]
	} else if m := subjectOrderRe.FindStringSubmatch(in.Subject); m != nil && (shop != nil || shopify) {
		f.Order = m[1]
	} else if links := linkHints(in.HTML, text); links.Order != "" {
		f.Order = links.Order
	}
	if f.Order == "" {
		return nil
	}
	var arrival, arrivalEnd time.Time
	statusText := in.Text
	if shop != nil && shop.Key == "ikea" {
		arrival, arrivalEnd = ikeaOrderEstimate(in)
		if !arrival.IsZero() {
			statusText = ikeaCollectionInstructionsRe.ReplaceAllString(statusText, " ")
		}
	}
	f.Status = orderStage(in.Subject)
	if f.Status == "" {
		f.Status = orderStage(firstChars(statusText, 1500))
	}
	if f.Status == "" && !arrival.IsZero() {
		f.Status = StageOrdered
	}
	if f.Status == "" || f.Status == StageOrdered {
		// A "Track package" button in the shop's email: a shipment section, often far down.
		if links := linkHints(in.HTML, text); links.TrackButton {
			if st := orderStage(statusText); st != "" && st != StageOrdered {
				f.Status = st
			} else if arrival.IsZero() {
				f.Status = StageShipped
			}
		}
	}
	if f.Status == "" {
		switch {
		case sellerMsgRe.MatchString(text):
			f.Line = "Seller message"
		case strings.Contains(strings.ToLower(text), "invoice") || strings.Contains(strings.ToLower(text), "receipt"):
			f.Line = "Receipt"
		case shop != nil || shopify || goodsRe.MatchString(text):
			f.Status = StageOrdered
		default:
			return nil // an order number alone, from an unknown sender with no order words, is no order
		}
	}
	if shop == nil && !shopify && !goodsRe.MatchString(text) {
		// Another sender's "order" with nothing shipped or picked up: a subscription, a domain, a
		// ticket or a permit, not a shop's order (shopping.md "Stores").
		return nil
	}
	if f.Status == StageOrdered || f.Status == "" {
		f.Start = atLocal(in.TS, nil, in.Zone)
	}
	switch f.Status {
	case StageOrdered, StageShipped, StageInTransit, StageOutForDelivery:
		if !arrival.IsZero() {
			f.ExpectedTS = arrival.UnixMilli()
			if arrivalEnd.IsZero() {
				f.ExpectedDate = arrival.Format(time.DateOnly)
			} else {
				f.ExpectedEnd, f.ExpectedWindow = arrivalEnd.UnixMilli(), true
			}
		}
	}
	if m := totalRe.FindStringSubmatch(text); m != nil {
		f.Total = money(m[1], m[2])
	}
	if f.Status == Refunded {
		if m := refundAmtRe.FindStringSubmatch(text); m != nil {
			if m[1] != "" {
				f.Refund = money(m[1], m[2])
			} else {
				f.Refund = money(m[3], m[4])
			}
		}
	}
	f.Items = orderItems(in, text)
	if f.Item == "" && len(f.Items) > 0 {
		f.Item = f.Items[0].Name
		f.MoreItems = len(f.Items) - 1
	}
	if m := quotedItemRe.FindStringSubmatch(strings.TrimSpace(in.Subject)); m != nil && f.Item == "" {
		f.Item = strings.TrimRight(strings.TrimSpace(m[1]), ".…")
	}
	if m := returnByRe.FindStringSubmatch(text); m != nil {
		if ds := findDates(m[1], in.TS); len(ds) > 0 {
			d := ds[0].date
			f.ReturnBy = time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 0, 0, zoneOf(in)).UnixMilli()
		}
	}
	if f.Status == StageDelivered {
		f.DeliveredTS = in.TS.UnixMilli()
	}
	if f.Line == "" {
		f.Line = StatusLabel(KindOrder, f.Status)
	}
	return []Finding{f}
}

// IKEA supplies a complete calendar date under a dedicated label. Repeated
// copies can agree when both the stored preview and MIME body contain it.
func ikeaOrderEstimate(in *Input) (time.Time, time.Time) {
	loc := zoneOf(in)
	var estimate, start, end time.Time
	var conflictingWindow bool
	for _, match := range ikeaEstimateRe.FindAllStringSubmatch(in.Text, -1) {
		value := strings.Join(strings.Fields(match[1]), " ")
		var day time.Time
		for _, layout := range []string{"Monday, January 2, 2006", "January 2, 2006"} {
			parsed, err := time.ParseInLocation(layout, value, loc)
			if err == nil {
				day = parsed
				break
			}
		}
		if day.IsZero() {
			continue
		}
		if !estimate.IsZero() && !estimate.Equal(day) {
			return time.Time{}, time.Time{}
		}
		estimate = day
		if match[2] == "" {
			continue
		}
		const layout = "2006-01-02 15:04"
		iso := day.Format("2006-01-02") + " "
		a, errStart := time.ParseInLocation(layout, iso+match[2], loc)
		b, errEnd := time.ParseInLocation(layout, iso+match[3], loc)
		if errStart != nil || errEnd != nil || !b.After(a) {
			continue
		}
		if !start.IsZero() && (!start.Equal(a) || !end.Equal(b)) {
			conflictingWindow = true
		}
		start, end = a, b
	}
	if start.IsZero() || conflictingWindow {
		return estimate, time.Time{}
	}
	return start, end
}

func zoneOf(in *Input) *time.Location {
	if in.Zone != nil {
		return in.Zone
	}
	return time.Local
}

// orderItems reads an order's lines: "Name × 2", "Name\nQuantity: 2", or the quoted product.
func orderItems(in *Input, text string) []OrderItem {
	var out []OrderItem
	seen := map[string]bool{}
	add := func(name string, qty int) {
		name = strings.TrimSpace(strings.Trim(name, "•-*"))
		if len(name) < 3 || seen[strings.ToLower(name)] || len(out) >= 20 {
			return
		}
		seen[strings.ToLower(name)] = true
		out = append(out, OrderItem{Name: name, Qty: qty})
	}
	for _, m := range qtyItemRe.FindAllStringSubmatch(text, 20) {
		n, _ := strconv.Atoi(m[2])
		add(m[1], n)
	}
	for _, m := range itemQtyRe.FindAllStringSubmatch(text, 20) {
		n, _ := strconv.Atoi(m[2])
		add(m[1], n)
	}
	return out
}

// paymentRules reads a PayPal or Klarna receipt: the merchant, the amount and the transaction.
func paymentRules(in *Input, svc *ShopStore) []Finding {
	text := in.Subject + "\n" + in.Text
	m := paymentToRe.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	f := Finding{Method: MethodRules}
	f.Kind = KindOrder
	f.Store = strings.TrimSpace(m[1])
	f.StoreKey = foldKey(f.Store)
	f.Payment = svc.Name
	if t := totalRe.FindStringSubmatch(text); t != nil {
		f.Total = money(t[1], t[2])
	}
	if t := txIDRe.FindStringSubmatch(text); t != nil {
		f.Confirmation = t[1]
	}
	f.Status = StageOrdered
	if strings.Contains(strings.ToLower(text), "refund") {
		f.Status = Refunded
		f.Refund = f.Total
	}
	f.Start = atLocal(in.TS, nil, in.Zone)
	f.Line = svc.Name + " receipt"
	if f.Total == "" && f.Confirmation == "" {
		return nil
	}
	return []Finding{f}
}

// priceWatchRules reads Keepa's and camelcamelcamel's price-drop alerts.
func priceWatchRules(in *Input) []Finding {
	domain := strings.ToLower(in.Domain)
	if !domainIs(domain, "keepa.com") && !domainIs(domain, "camelcamelcamel.com") {
		return nil
	}
	text := in.Subject + "\n" + in.Text
	if !priceDropRe.MatchString(text) {
		return nil
	}
	f := Finding{Method: MethodRules}
	f.Kind = KindPriceWatch
	f.Company = "Keepa"
	if domainIs(domain, "camelcamelcamel.com") {
		f.Company = "camelcamelcamel"
	}
	if m := asinRe.FindStringSubmatch(text + " " + in.HTML); m != nil {
		f.Confirmation = m[1]
	}
	if m := productRe.FindStringSubmatch(text); m != nil {
		f.Name = strings.TrimSpace(m[1])
	}
	if f.Name == "" {
		f.Name = cut(strings.TrimSpace(in.Subject), 60)
	}
	if m := nowPriceRe.FindStringSubmatch(text); m != nil {
		f.Total = money(m[1], m[2])
	}
	f.Store, f.StoreKey = "Amazon", "amazon"
	f.Status = PriceDropped
	f.Start = atLocal(in.TS, nil, in.Zone)
	f.Line = strings.TrimSpace("Price drop " + f.Total)
	return []Finding{f}
}

// listingRules reads Kijiji's and Craigslist's relayed replies: one conversation per ad and person.
func listingRules(in *Input) []Finding {
	domain := strings.ToLower(in.Domain)
	site := ""
	switch {
	case domainIs(domain, "kijiji.ca"):
		site = "Kijiji"
	case domainIs(domain, "craigslist.org"):
		site = "Craigslist"
	default:
		return nil
	}
	text := in.Subject + "\n" + in.Text
	f := Finding{Method: MethodRules}
	f.Kind = KindListing
	f.Company = site
	if m := adIDRe.FindStringSubmatch(text + "\n" + in.HTML); m != nil {
		f.Confirmation = firstNonEmpty(m[1], m[2])
	}
	if m := replyAboutRe.FindStringSubmatch(in.Subject); m != nil {
		f.Name = strings.TrimSpace(m[1])
	}
	if f.Name == "" {
		f.Name = cut(strings.TrimSpace(strings.TrimPrefix(in.Subject, "Re:")), 60)
	}
	// The person writing, as the relay names them ("Alice via Kijiji").
	who := in.FromName
	for _, sep := range []string{" via ", " (via", " - "} {
		if i := strings.Index(who, sep); i > 0 {
			who = who[:i]
		}
	}
	f.Passengers = []string{strings.TrimSpace(who)}
	if f.Confirmation == "" && f.Name == "" {
		return nil
	}
	// The ad's page on the site, where the user can answer.
	for _, u := range siteURLRe.FindAllString(text+"\n"+in.HTML, -1) {
		if f.Confirmation == "" || strings.Contains(u, f.Confirmation) {
			f.ManageURL = u
			break
		}
	}
	f.Status = StatusConfirmed
	f.Start = atLocal(in.TS, nil, in.Zone)
	f.Line = "Message"
	return []Finding{f}
}

// freeMail is a personal mailbox's domain: a person writing, never a shop.
func freeMail(domain string) bool {
	for _, d := range []string{"gmail.com", "googlemail.com", "outlook.com", "hotmail.com", "live.com", "yahoo.com", "yahoo.ca",
		"icloud.com", "me.com", "proton.me", "protonmail.com", "aol.com", "gmx.com"} {
		if domain == d {
			return true
		}
	}
	return false
}

// ReturnWindow is an order's return-by instant and whether it is the shop's usual window, an
// estimate, rather than a date the shop stated (shopping.md "Returns and refunds").
func ReturnWindow(d *Details, deliveredTS int64) (ts int64, estimated bool) {
	if d.ReturnBy > 0 {
		return d.ReturnBy, false
	}
	shop := ShopByKey(d.StoreKey)
	if shop == nil || shop.ReturnDays == 0 || deliveredTS == 0 || d.Food {
		return 0, false
	}
	return deliveredTS + int64(shop.ReturnDays)*24*3600*1000, true
}
