package tracking

import (
	"regexp"
	"strings"
	"time"
)

// Car rentals without markup (tracking.md "Car rentals").

// RentalCompany is a car rental company `most` recognises.
type RentalCompany struct {
	Name    string
	Domains []string
}

// RentalCompanies are the companies read by rule.
var RentalCompanies = []RentalCompany{
	{"Enterprise", []string{"enterprise.com", "enterprise.ca", "enterprise.co.uk", "ehi.com"}},
	{"National", []string{"nationalcar.com", "nationalcar.ca"}},
	{"Hertz", []string{"hertz.com", "hertz.ca", "hertz.co.uk", "hertz.de"}},
	{"Avis", []string{"avis.com", "avis.ca", "avis.co.uk", "avis.de"}},
	{"Budget", []string{"budget.com", "budget.ca", "budget.co.uk"}},
	{"Alamo", []string{"alamo.com", "alamo.ca"}},
	{"Sixt", []string{"sixt.com", "sixt.ca", "sixt.de", "sixt.at"}},
	{"Europcar", []string{"europcar.com", "europcar.ca", "europcar.de", "europcar.at"}},
	{"Turo", []string{"turo.com"}},
}

func rentalOfDomain(domain string) *RentalCompany {
	for i := range RentalCompanies {
		for _, d := range RentalCompanies[i].Domains {
			if domainIs(domain, d) {
				return &RentalCompanies[i]
			}
		}
	}
	return nil
}

var (
	rentalWordRe   = regexp.MustCompile(`(?i)\b(?:car rental|rental car|rent a car|your rental|vehicle|pick[- ]?up)\b`)
	pickupLabelRe  = regexp.MustCompile(`(?i)\bpick[- ]?up\b`)
	returnLabelRe  = regexp.MustCompile(`(?i)\b(?:return|drop[- ]?off)\b`)
	confirmationRe = regexp.MustCompile(`(?i)\b(?:confirmation|reservation|booking)\s*(?:number|no\.?|#|code)?\s*[:#]?\s*([A-Z0-9][A-Z0-9-]{4,19})\b`)
	carClassRe     = regexp.MustCompile(`(?im)^\s*(?:car class|vehicle class|car type|vehicle|car)\s*:\s*([^\n]{3,60})$`)
	locationLineRe = regexp.MustCompile(`(?im)^\s*(?:location|branch|address)?\s*:?\s*([^\n]*(?:airport|station|centre|center|downtown|branch|terminal|\([A-Z]{3}\))[^\n]*)$`)
	manageLinkRe   = regexp.MustCompile(`(?i)href\s*=\s*["'](https://[^"']*(?:manage|modify|view|reservation|booking)[^"']*)["']`)
)

// rentalRules finds a car rental in an email from a rental company or a booking site.
func rentalRules(in *Input) []Finding {
	domain := strings.ToLower(in.Domain)
	if domain == "" {
		if _, d, ok := strings.Cut(strings.ToLower(in.From), "@"); ok {
			domain = d
		}
	}
	text := in.Subject + "\n" + in.Text
	company := rentalOfDomain(domain)
	if company == nil {
		if !IsTravelAgency(domain) {
			return nil
		}
		low := strings.ToLower(text)
		for i := range RentalCompanies {
			if containsWord(low, strings.ToLower(RentalCompanies[i].Name)) && rentalWordRe.MatchString(text) {
				company = &RentalCompanies[i]
				break
			}
		}
		if company == nil {
			return nil
		}
	}
	pick := pickupLabelRe.FindStringIndex(text)
	if pick == nil {
		return nil
	}
	ret := returnLabelRe.FindStringIndex(text[pick[1]:])
	pickEnd := len(text)
	var retSec string
	if ret != nil {
		pickEnd = pick[1] + ret[0]
		retSec = text[pick[1]+ret[0]:]
	}
	pickSec := text[pick[0]:pickEnd]
	f := Finding{Method: MethodRules}
	f.Kind = KindCar
	f.Company = company.Name
	for _, m := range confirmationRe.FindAllStringSubmatch(text, -1) {
		if hasDigit(m[1]) {
			f.Confirmation = strings.ToUpper(m[1])
			break
		}
	}
	if m := carClassRe.FindStringSubmatch(in.Text); m != nil {
		f.Name = strings.TrimSpace(m[1])
	}
	f.From, f.Start = rentalEnd(pickSec, in)
	if retSec != "" {
		f.To, f.End = rentalEnd(retSec, in)
		if f.To.Name == "" && f.To.Code == "" {
			f.To = f.From
		}
	}
	if f.Start.Local == "" || f.Confirmation == "" && f.Start.Local == "" {
		return nil
	}
	if m := manageLinkRe.FindStringSubmatch(in.HTML); m != nil {
		f.ManageURL = safeLink(in, strings.ReplaceAll(m[1], "&amp;", "&"), "")
	}
	f.Status = StatusConfirmed
	if strings.Contains(strings.ToLower(in.Subject), "cancel") {
		f.Status = StatusCancelled
	}
	f.Line = StatusLabel(KindCar, f.Status)
	return []Finding{f}
}

// rentalEnd reads one end of a rental from its section: the place and the local date and time.
func rentalEnd(sec string, in *Input) (Place, Times) {
	var p Place
	if m := parenCodeRe.FindStringSubmatch(sec); m != nil && knownAirport(m[1]) {
		p.Code = m[1]
	}
	if m := locationLineRe.FindStringSubmatch(firstChars(sec, 400)); m != nil {
		name := strings.TrimSpace(m[1])
		if i := strings.Index(name, "("); i > 0 {
			name = strings.TrimSpace(name[:i])
		}
		p.Name = name
	}
	if p.Name == "" && p.Code != "" {
		p.Name = AirportName(p.Code)
	}
	ds := findDates(firstChars(sec, 300), in.TS)
	if len(ds) == 0 {
		return p, Times{}
	}
	d := ds[0].date
	t := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	for _, c := range findClocks(firstChars(sec, 300)) {
		if c.pos >= ds[0].pos-40 {
			t = time.Date(d.Year(), d.Month(), d.Day(), c.h, c.m, 0, 0, time.UTC)
			return p, atLocal(t, AirportZone(p.Code), in.Zone)
		}
	}
	return p, Times{Local: d.Format("2006-01-02"), TS: atLocal(t, AirportZone(p.Code), in.Zone).TS}
}
