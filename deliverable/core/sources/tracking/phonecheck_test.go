package tracking

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"most/core/sources/gmail"
	"most/core/store"
	trk "most/core/tracking"
)

// TestPhoneCopy runs the backfill read-only against a copy of a phone's most.db (tracking.md
// "Backfill"). It is skipped unless TRACKING_DB names the copy; TRACKING_BLOBS names its blobs
// directory. The database is copied again into a temporary directory first, so even the copy is
// left untouched. It prints counts only: never numbers, codes, names or text (safety.md).
func TestPhoneCopy(t *testing.T) {
	src := os.Getenv("TRACKING_DB")
	if src == "" {
		t.Skip("TRACKING_DB not set")
	}
	dir := t.TempDir()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := copyFile(src+suffix, filepath.Join(dir, "most.db"+suffix)); err != nil && suffix == "" {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(dir, "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := store.New(db)
	ctx := context.Background()
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	// Price watches are kept only when on; on here, to count them.
	_ = st.SetPref(ctx, prefScope, "price_watch", "1")
	blobs := os.Getenv("TRACKING_BLOBS")
	pics := map[string][]byte{}
	loc, _ := time.LoadLocation("America/Toronto")
	e := New(Options{Store: st, Secrets: memSecrets{}, Loc: func() *time.Location { return loc },
		Blobs: func(ref string) ([]byte, error) {
			if blobs == "" || len(ref) < 3 || strings.ContainsAny(ref, `/\.`) {
				return nil, fmt.Errorf("no blob")
			}
			return os.ReadFile(filepath.Join(blobs, ref[:2], ref))
		},
		// Pictures stay in memory: nothing is written next to the copy, nothing is fetched.
		PutBlob: func(data []byte) (string, error) {
			uri := fmt.Sprintf("mem://%d", len(pics))
			pics[uri] = data
			return uri, nil
		},
		ReadBlob: func(uri string) ([]byte, error) {
			if d, ok := pics[uri]; ok {
				return d, nil
			}
			return nil, fmt.Errorf("no picture")
		}})
	started := time.Now()
	res, err := e.Backfill(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("read %d emails and %d texts in %s; parsed in full %d\n", res.Emails, res.Texts, time.Since(started).Round(time.Millisecond), res.Parsed)
	fmt.Printf("findings: %d from markup, %d from rules, %d from unauthenticated sources\n", res.Markup, res.Rules, res.FailedAuth)
	fmt.Printf("created: %d deliveries, %d flights, %d other bookings; groups not created: %v\n", res.Deliveries, res.Flights, res.Others, res.SkippedByWhy)
	fmt.Printf("deliveries by carrier: %s\nflights by airline: %s\nrides by service: %s\n", counts(res.ByCarrier), counts(res.ByAirline), counts(res.ByService))
	fmt.Printf("past (archived) by kind and year: %s\npast flights by airline: %s\ntrips: %d past, %d upcoming\n",
		counts(res.PastByYear), counts(res.PastByAirline), res.PastTrips, res.UpcomingTrips)
	// Which kind of sender the past items came from: an airline, a booking site, or another sender.
	if rows, err := db.Query(`SELECT t.kind, it.payload FROM most_tracking t JOIN most_tracking_source s ON s.tracking_id = t.id
		JOIN most_item it ON it.native_id = s.item_native_id WHERE t.archived_ts > 0 AND t.kind <> 'delivery'`); err == nil {
		by := map[string]int{}
		for rows.Next() {
			var kind, payload string
			if rows.Scan(&kind, &payload) != nil {
				continue
			}
			var p struct {
				From struct {
					Addr string `json:"addr"`
				} `json:"from"`
			}
			_ = json.Unmarshal([]byte(payload), &p)
			_, dom, _ := strings.Cut(strings.ToLower(p.From.Addr), "@")
			cat := "other"
			for _, a := range trk.Airlines {
				for _, d := range a.Domains {
					if dom == d || strings.HasSuffix(dom, "."+d) {
						cat = "airline:" + a.Code
					}
				}
			}
			if cat == "other" && trk.IsTravelAgency(dom) {
				cat = "booking site"
			}
			by[kind+" from "+cat]++
		}
		rows.Close()
		fmt.Printf("past item sources by sender: %s\n", counts(by))
	}
	// Shopping (shopping.md): orders by known store (any other shop is "other"), returns, refunds,
	// food, payments, price watches and listings. Counts only.
	if rows, err := db.Query(`SELECT t.id, t.kind, t.status, t.card FROM most_tracking t WHERE t.kind IN ('order', 'pricewatch', 'listing')`); err == nil {
		byStore, shop := map[string]int{}, map[string]int{}
		type ord struct {
			id int64
			d  trk.Details
		}
		var orders []ord
		for rows.Next() {
			var id int64
			var kind, status, card string
			if rows.Scan(&id, &kind, &status, &card) != nil {
				continue
			}
			var d trk.Details
			_ = json.Unmarshal([]byte(card), &d)
			shop[kind]++
			if kind != trk.KindOrder {
				continue
			}
			orders = append(orders, ord{id, d})
			name := "other"
			if s := trk.ShopByKey(d.StoreKey); s != nil {
				name = s.Name
			}
			byStore[name]++
			switch {
			case trk.ReturnOpen(status):
				shop["open returns"]++
			case status == trk.Refunded:
				shop["refunds"]++
			}
			if d.Food {
				shop["food orders"]++
			}
			if d.Payment != "" {
				shop["with a payment receipt"]++
			}
		}
		rows.Close()
		for _, o := range orders {
			if len(e.orderParcels(ctx, o.id)) > 0 {
				shop["orders with parcels"]++
			}
			// Chat pictures: an embedded one now, remote ones that would be fetched once allowed.
			p := e.picturesOf(ctx, o.id)
			embedded, remote := 0, 0
			for _, x := range p.Pics {
				if x.Blob != "" {
					embedded++
				} else if x.URL != "" && !x.Failed {
					remote++
				}
			}
			switch {
			case embedded > 0:
				shop["picture: embedded"]++
			case remote > 0:
				shop["picture: remote only"]++
			default:
				shop["picture: none"]++
			}
			if embedded+remote > 1 {
				shop["picture: several items"]++
			}
			if rel := e.relatedRows(ctx, o.id); embedded+remote == 0 && len(rel) > 0 && len(e.picturesOf(ctx, rel[0]).Pics) > 0 {
				shop["picture: from its parcel"]++
			}
		}
		fmt.Printf("shopping: %s\norders by store: %s\n", counts(shop), counts(byStore))
	}
	// A rough estimate of the lookback's matches: the stored emails the search phrases match, per
	// account, scaled from the stored span to the lookback's days.
	if rows, err := db.Query(`SELECT it.account_id, it.ts, it.payload FROM most_item it WHERE it.kind = 'email' AND it.from_me = 0`); err == nil {
		type acc struct {
			n, hit    int
			min, maxT int64
		}
		per := map[string]*acc{}
		for rows.Next() {
			var id, payload string
			var ts int64
			if rows.Scan(&id, &ts, &payload) != nil {
				continue
			}
			a := per[id]
			if a == nil {
				a = &acc{min: ts, maxT: ts}
				per[id] = a
			}
			a.n++
			a.min, a.maxT = min(a.min, ts), max(a.maxT, ts)
			var p struct {
				Subject string `json:"subject"`
				Text    string `json:"text"`
			}
			_ = json.Unmarshal([]byte(payload), &p)
			l := strings.ToLower(p.Subject + "\n" + p.Text)
			for _, ph := range gmail.LookbackPhrases {
				if strings.Contains(l, ph) {
					a.hit++
					break
				}
			}
		}
		rows.Close()
		i := 0
		for _, a := range per {
			i++
			days := max(1, float64(a.maxT-a.min)/float64(24*time.Hour/time.Millisecond))
			est := float64(a.hit) * float64(LookbackDays) / days
			fmt.Printf("account %d: %d stored emails over %.0f days, %d match the lookback phrases; about %.0f in %d days (cap %d)\n",
				i, a.n, days, a.hit, est, LookbackDays, LookbackLimit)
		}
	}
	// Per chat: kind, status, how many sources and how they were found; no data.
	rows, err := db.Query(`SELECT t.kind, t.status, c.archived,
		(SELECT COUNT(*) FROM most_tracking_source s WHERE s.tracking_id = t.id),
		(SELECT COUNT(*) FROM most_tracking_source s WHERE s.tracking_id = t.id AND s.method = 'markup'),
		(SELECT COUNT(*) FROM most_tracking_source s WHERE s.tracking_id = t.id AND s.authenticated = 0),
		(SELECT COUNT(*) FROM most_tracking_source s WHERE s.tracking_id = t.id AND s.item_native_id LIKE '$%'), t.card
		FROM most_tracking t JOIN most_conversation c ON c.id = t.conversation_id ORDER BY t.kind, t.status`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, status, card string
		var archived bool
		var n, markup, unauth, texts int
		if err = rows.Scan(&kind, &status, &archived, &n, &markup, &unauth, &texts, &card); err != nil {
			t.Fatal(err)
		}
		var d trk.Details
		_ = json.Unmarshal([]byte(card), &d)
		has := []string{}
		for name, ok := range map[string]bool{"store": d.Store != "", "item": d.Item != "", "order": d.Order != "", "parcels": len(d.Parcels) > 0,
			"route": d.From.Code != "" && d.To.Code != "", "times": d.Depart.Local != "", "pnr": d.PNR != "", "expected": d.ExpectedTS > 0} {
			if ok {
				has = append(has, name)
			}
		}
		sort.Strings(has)
		fmt.Printf("  %s %s archived=%v sources=%d markup=%d unauthenticated=%d texts=%d has=%v\n", kind, status, archived, n, markup, unauth, texts, has)
	}
}

func counts(m map[string]int) string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, m[k]))
	}
	return strings.Join(parts, " ")
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
