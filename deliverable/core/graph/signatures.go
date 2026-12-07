package graph

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

// Email signatures as a location source (graph.md "Where people live", email.md "Signatures"):
// the place in a sender's email signatures is a located_in claim about their email identity. The
// signatures themselves are read by the core (package signatures, gated by Settings → People &
// contacts); Graph only records the places it is handed, while this source is on, so Forget
// removes them.

// SourceSignatures gives the places in people's email signatures.
const SourceSignatures = "mail.signatures"

func init() {
	Sources = append(Sources, Source{ID: SourceSignatures, Name: "Email signatures", Group: "Your messages and mail",
		Reads: "The city or address in the signatures of emails people send you, as read on this device (Settings › People & contacts › Email signatures).",
		Gives: "Where people live or work, from their email signature.", Class: "green", Handling: "ingest", Hosts: []string{},
		Needs: "Email signatures on", DefaultOn: true, Stored: true})
}

// SignaturePlace is a sender's best place from their signatures, as the core hands it over.
type SignaturePlace struct {
	// Address is the sender's normalized email address.
	Address string
	Text    string
	// Street is true for a street address, false for a city.
	Street bool
	// Emails is how many of the sender's emails' signatures held it; LastTS the latest.
	Emails int
	LastTS int64
}

// SignatureCertainty is a signature place's certainty: 0.45 for a city and 0.6 for a street
// address in one email, each further email taking a third of the remaining doubt, at most 0.84 so
// a signature alone never makes a place certain.
func SignatureCertainty(street bool, emails int) float64 {
	base := 0.45
	if street {
		base = 0.6
	}
	if emails < 1 {
		emails = 1
	}
	return math.Round(math.Min(0.84, 1-(1-base)*math.Pow(2.0/3, float64(emails-1)))*100) / 100
}

// SignatureEvidence says where a place comes from, in words.
func SignatureEvidence(emails int, lastTS int64, loc *time.Location) string {
	day := ""
	if lastTS > 0 {
		if loc == nil {
			loc = time.Local
		}
		day = " · " + time.UnixMilli(lastTS).In(loc).Format("2 Jan")
	}
	if emails <= 1 {
		return "In the signature of their email" + day
	}
	return fmt.Sprintf("In the signature of %d of their emails%s", emails, day)
}

// RecordSignaturePlaces makes Graph's signature claims match places, the full current set: new
// and changed places are recorded, and places no longer in it are forgotten. It reports whether
// anything changed.
func (g *Graph) RecordSignaturePlaces(ctx context.Context, places []SignaturePlace) (bool, error) {
	if g.State() != StateOn || !g.SourceOn(ctx, SourceSignatures) {
		return false, nil
	}
	db, err := g.conn(true)
	if err != nil {
		return false, nil
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	now := g.now().UnixMilli()
	changed := false
	keep := map[string]bool{}
	for _, p := range places {
		anchor := g.emailAnchor(ctx, p.Address)
		if anchor == "" || hidden[anchor] {
			continue
		}
		place, precision, ok := PlaceOfText(p.Text)
		if !ok {
			continue
		}
		if p.Street {
			place.Address = p.Text
		}
		ref := "signature/" + p.Address
		keep[ref] = true
		certainty := SignatureCertainty(p.Street, p.Emails)
		raw := map[string]any{"address": p.Address, "text": p.Text, "street": p.Street, "certainty": math.Round(certainty*100) / 100}
		obsID, isNew, err := addObservation(ctx, tx, &Observation{Source: SourceSignatures, SourceRef: ref, Handling: "ingest",
			ObservedTS: p.LastTS, Extractor: SourceSignatures, ExtractorVersion: 1, Raw: raw})
		if err != nil {
			return false, err
		}
		if !isNew {
			continue
		}
		subject, err := ensureEntity(ctx, tx, EntityIdentity, anchor, "")
		if err != nil {
			return false, err
		}
		claim := LocatedInClaim(place, precision, certainty, SignatureEvidence(p.Emails, p.LastTS, g.loc()))
		if _, err = reconcileClaims(ctx, tx, subject, SourceSignatures, ref, obsID, []newClaim{claim}, now); err != nil {
			return false, err
		}
		if _, err = deleteObservations(ctx, tx, `source = ? AND source_ref = ? AND id <> ?`, SourceSignatures, ref, obsID); err != nil {
			return false, err
		}
		changed = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT source_ref FROM g_observation WHERE source = ?`, SourceSignatures)
	if err != nil {
		return false, err
	}
	var stale []string
	for rows.Next() {
		var ref string
		if err = rows.Scan(&ref); err != nil {
			rows.Close()
			return false, err
		}
		if !keep[ref] {
			stale = append(stale, ref)
		}
	}
	rows.Close()
	for _, ref := range stale {
		if _, err = deleteObservations(ctx, tx, `source = ? AND source_ref = ?`, SourceSignatures, ref); err != nil {
			return false, err
		}
		changed = true
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if changed {
		g.dropMoments()
	}
	return changed, nil
}

// emailAnchor is the identity anchor of an email address, "<network>/<address>", on the first
// email network that has it.
func (g *Graph) emailAnchor(ctx context.Context, address string) string {
	var network string
	err := g.main.QueryRowContext(ctx, `SELECT network FROM most_identity WHERE native_id = ? AND network IN ('gmail', 'outlook', 'email', 'imap', 'pop3')
		ORDER BY CASE network WHEN 'gmail' THEN 0 WHEN 'outlook' THEN 1 ELSE 2 END LIMIT 1`, strings.ToLower(address)).Scan(&network)
	if err != nil {
		return ""
	}
	return network + "/" + strings.ToLower(address)
}
