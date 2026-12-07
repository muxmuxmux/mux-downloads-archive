package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Sender logos (sender-logos.md, data-model.md "Sender logos"): Gmail's DMARC verdicts per sender
// and domain, and the per-domain cache of BIMI logos and website icons. A local cache, never synced.

// Logo kinds.
const (
	LogoBIMI    = "bimi"
	LogoFavicon = "favicon"
)

// Logo statuses.
const (
	LogoOK      = "ok"
	LogoNone    = "none"
	LogoInvalid = "invalid"
)

// Global preference keys (data-model.md "Preferences").
const (
	PrefLogosBIMI    = "logos.bimi"
	PrefLogosFavicon = "logos.favicon"
)

// AuthDKIMPass is a kept verdict of aligned DKIM without a DMARC result, which authenticates
// website icons only (sender-logos.md "Authenticated senders").
const AuthDKIMPass = "dkim_pass"

// RecentFailMS is how long a DMARC fail keeps a domain from any logo (sender-logos.md).
const RecentFailMS = 30 * 24 * 60 * 60 * 1000

// RecordSenderAuth keeps a message's DMARC outcome as the latest for its sender address and its
// organisational domain, unless a later message's result is already kept. An empty outcome (no
// Gmail verdict) is not recorded.
func (s *Store) RecordSenderAuth(ctx context.Context, address, domain, orgDomain, outcome string, ts int64) error {
	address, domain, orgDomain = strings.ToLower(address), strings.ToLower(domain), strings.ToLower(orgDomain)
	if address == "" || orgDomain == "" || outcome == "" {
		return nil
	}
	if _, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_sender_auth (address, domain, org_domain, result, ts) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (address) DO UPDATE SET domain = excluded.domain, org_domain = excluded.org_domain,
			result = excluded.result, ts = excluded.ts
		WHERE excluded.ts >= most_sender_auth.ts`, address, domain, orgDomain, outcome, ts); err != nil {
		return err
	}
	fail := int64(0)
	if outcome == "fail" {
		fail = ts
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_domain_auth (org_domain, result, ts, last_fail_ts) VALUES (?, ?, ?, ?)
		ON CONFLICT (org_domain) DO UPDATE SET
			result = CASE WHEN excluded.ts >= most_domain_auth.ts THEN excluded.result ELSE most_domain_auth.result END,
			ts = MAX(excluded.ts, most_domain_auth.ts),
			last_fail_ts = MAX(excluded.last_fail_ts, most_domain_auth.last_fail_ts)`, orgDomain, outcome, ts, fail)
	return err
}

// RecordSenderBulk keeps whether a verdict-bearing message was bulk mail as the latest for its
// sender address, unless a later message's marker is already kept (sender-logos.md "Automated
// senders").
func (s *Store) RecordSenderBulk(ctx context.Context, address string, bulk bool, ts int64) error {
	address = strings.ToLower(address)
	if address == "" {
		return nil
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_sender_bulk (address, bulk, ts) VALUES (?, ?, ?)
		ON CONFLICT (address) DO UPDATE SET bulk = excluded.bulk, ts = excluded.ts
		WHERE excluded.ts >= most_sender_bulk.ts`, address, bulk, ts)
	return err
}

// SenderAuth is a sender address's latest verdict.
type SenderAuth struct {
	Address, OrgDomain, Result string
	TS                         int64
}

// DomainAuth is a domain's latest verdict and its latest fail.
type DomainAuth struct {
	Result     string
	TS, FailTS int64
}

// Blocked reports whether the domain may show no logo: its latest mail failed DMARC, or it failed
// within RecentFailMS before nowMS.
func (d DomainAuth) Blocked(nowMS int64) bool {
	return d.Result == "fail" || (d.FailTS > 0 && nowMS-d.FailTS < RecentFailMS)
}

// AuthState is every kept verdict.
type AuthState struct {
	// Senders are the latest verdicts by lowercased address.
	Senders map[string]SenderAuth
	// Domains are the latest verdicts by organisational domain.
	Domains map[string]DomainAuth
	// Bulk holds the lowercased sender addresses whose latest verdict-bearing message was bulk mail.
	Bulk map[string]bool
}

// EmailRecipientAddresses provides exact To and Cc evidence from saved mail. Bcc is read only
// from a visible outgoing copy's retained MIME, without turning it into a contact or an index key.
func (s *Store) EmailRecipientAddresses(ctx context.Context) (map[string]bool, error) {
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT LOWER(i.native_id) FROM most_identity i
		WHERE INSTR(i.native_id, '@') > 0
			AND EXISTS (
				SELECT 1 FROM most_item_identity ii JOIN most_item it ON it.id = ii.item_id
				JOIN most_account a ON a.id = it.account_id AND a.kind = 'email' AND a.network = i.network
				WHERE ii.identity_id = i.id AND it.kind = 'email' AND ii.role IN ('to', 'cc')
					AND LOWER(i.native_id) <> LOWER(a.login_id) AND `+searchableItemSQL+`
			)
			AND NOT EXISTS (SELECT 1 FROM most_self_identity self
				WHERE self.network = i.network AND self.native_id = i.native_id AND self.state = 'mine')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var addr string
		if err := rows.Scan(&addr); err != nil {
			return nil, err
		}
		out[addr] = true
	}
	return out, rows.Err()
}

// RecentLogoMail is the bounded local starting point for existing recipient icons.
func (s *Store) RecentLogoMail(ctx context.Context, limit int) ([]int64, error) {
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT it.id FROM most_item it
		JOIN most_account a ON a.id = it.account_id AND a.kind = 'email'
		WHERE it.kind = 'email' AND `+searchableItemSQL+`
		ORDER BY it.ts DESC, it.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []int64
	for rows.Next() {
		var itemID int64
		if err := rows.Scan(&itemID); err != nil {
			return nil, err
		}
		items = append(items, itemID)
	}
	return items, rows.Err()
}

// LoadAuthState reads every kept verdict.
func (s *Store) LoadAuthState(ctx context.Context) (*AuthState, error) {
	st := &AuthState{Senders: map[string]SenderAuth{}, Domains: map[string]DomainAuth{}, Bulk: map[string]bool{}}
	rows, err := s.DB.QueryContext(ctx, `SELECT address, org_domain, result, ts FROM most_sender_auth`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a SenderAuth
		if err = rows.Scan(&a.Address, &a.OrgDomain, &a.Result, &a.TS); err != nil {
			rows.Close()
			return nil, err
		}
		st.Senders[a.Address] = a
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.DB.QueryContext(ctx, `SELECT org_domain, result, ts, last_fail_ts FROM most_domain_auth`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d DomainAuth
		var org string
		if err = rows.Scan(&org, &d.Result, &d.TS, &d.FailTS); err != nil {
			return nil, err
		}
		st.Domains[org] = d
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	rows, err = s.DB.QueryContext(ctx, `SELECT address FROM most_sender_bulk WHERE bulk = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		if err = rows.Scan(&a); err != nil {
			return nil, err
		}
		st.Bulk[a] = true
	}
	return st, rows.Err()
}

// SenderLogo is one domain's cached lookup of one kind.
type SenderLogo struct {
	OrgDomain string `json:"domain"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	// Blob is the PNG's mxc URI when Status is ok.
	Blob string `json:"avatar,omitempty"`
	// Verified marks a logo from a Verified Mark Certificate.
	Verified  bool   `json:"verified,omitempty"`
	Detail    string `json:"detail,omitempty"`
	CheckedTS int64  `json:"checked_ts"`
}

// Usable reports whether the lookup found a logo.
func (l *SenderLogo) Usable() bool { return l != nil && l.Status == LogoOK && l.Blob != "" }

// ExpireSenderLogos makes every cached lookup of a kind due again, keeping its result (and picture)
// until the new lookup replaces it.
func (s *Store) ExpireSenderLogos(ctx context.Context, kind string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_sender_logo SET checked_ts = 0 WHERE kind = ?`, kind)
	return err
}

// SetSenderLogo stores a lookup's result.
func (s *Store) SetSenderLogo(ctx context.Context, l *SenderLogo) error {
	if l.OrgDomain == "" || l.Kind == "" {
		return errors.New("a sender logo needs a domain and a kind")
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_sender_logo (org_domain, kind, status, blob, verified, detail, checked_ts) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (org_domain, kind) DO UPDATE SET status = excluded.status, blob = excluded.blob,
			verified = excluded.verified, detail = excluded.detail, checked_ts = excluded.checked_ts`,
		strings.ToLower(l.OrgDomain), l.Kind, l.Status, l.Blob, l.Verified, l.Detail, l.CheckedTS)
	return err
}

// TouchSenderLogoLookup records a blocked refresh without replacing concurrently updated artwork.
func (s *Store) TouchSenderLogoLookup(ctx context.Context, l *SenderLogo, checkedTS int64) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE most_sender_logo SET checked_ts = ?
		WHERE org_domain = ? AND kind = ? AND checked_ts = ? AND blob = ? AND status = 'ok'`,
		checkedTS, l.OrgDomain, l.Kind, l.CheckedTS, l.Blob)
	return err
}

// ReplaceSenderLogoBlob reframes an existing image without changing evidence or cache age.
// It leaves a newer lookup's image untouched.
func (s *Store) ReplaceSenderLogoBlob(ctx context.Context, l *SenderLogo, blob string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE most_sender_logo SET blob = ?
		WHERE org_domain = ? AND kind = ? AND blob = ? AND status = 'ok'`,
		blob, l.OrgDomain, l.Kind, l.Blob)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SenderLogo returns one domain's cached lookup of one kind, or nil.
func (s *Store) SenderLogo(ctx context.Context, orgDomain, kind string) (*SenderLogo, error) {
	l := &SenderLogo{}
	err := s.DB.QueryRowContext(ctx, `SELECT org_domain, kind, status, blob, verified, detail, checked_ts
		FROM most_sender_logo WHERE org_domain = ? AND kind = ?`, strings.ToLower(orgDomain), kind).
		Scan(&l.OrgDomain, &l.Kind, &l.Status, &l.Blob, &l.Verified, &l.Detail, &l.CheckedTS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return l, err
}

// SenderLogos returns every cached lookup, by kind and then organisational domain.
func (s *Store) SenderLogos(ctx context.Context) (map[string]map[string]*SenderLogo, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT org_domain, kind, status, blob, verified, detail, checked_ts FROM most_sender_logo`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]*SenderLogo{LogoBIMI: {}, LogoFavicon: {}}
	for rows.Next() {
		l := &SenderLogo{}
		if err = rows.Scan(&l.OrgDomain, &l.Kind, &l.Status, &l.Blob, &l.Verified, &l.Detail, &l.CheckedTS); err != nil {
			return nil, err
		}
		if out[l.Kind] == nil {
			out[l.Kind] = map[string]*SenderLogo{}
		}
		out[l.Kind][l.OrgDomain] = l
	}
	return out, rows.Err()
}

// LogoVerifiedByBlob reports whether a picture is a BIMI logo from a Verified Mark Certificate.
func (s *Store) LogoVerifiedByBlob(ctx context.Context, blob string) (bool, error) {
	if blob == "" {
		return false, nil
	}
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_sender_logo WHERE kind = ? AND status = ? AND blob = ? AND verified = 1`,
		LogoBIMI, LogoOK, blob).Scan(&n)
	return n > 0, err
}

// LogoSettings are the global sender-logo switches.
type LogoSettings struct {
	BIMI    bool `json:"bimi"`
	Favicon bool `json:"favicon"`
}

// LogoSettings reads the switches: both on unless the user turned them off ("0"). An earlier
// explicit "1" for website icons stays on (sender-logos.md "Settings").
func (s *Store) LogoSettings(ctx context.Context) (LogoSettings, error) {
	p, err := s.Prefs(ctx, "")
	if err != nil {
		return LogoSettings{}, err
	}
	return LogoSettings{BIMI: p[PrefLogosBIMI] != "0", Favicon: p[PrefLogosFavicon] != "0"}, nil
}

// SetLogoSettings stores the switches. Turning one off is stored as "0", so the choice survives a
// change of default; on is the default and stored as no row.
func (s *Store) SetLogoSettings(ctx context.Context, ls LogoSettings) error {
	bimi, fav := "", ""
	if !ls.BIMI {
		bimi = "0"
	}
	if !ls.Favicon {
		fav = "0"
	}
	if err := s.SetPref(ctx, "", PrefLogosBIMI, bimi); err != nil {
		return err
	}
	return s.SetPref(ctx, "", PrefLogosFavicon, fav)
}

// EmailItemBlobs calls fn with the raw-MIME blob and date of every stored email item from someone
// else on an account of one of networks, oldest first, for reading their verdicts once.
func (s *Store) EmailItemBlobs(ctx context.Context, networks []string, fn func(blobRef string, ts int64) error) error {
	if len(networks) == 0 {
		return nil
	}
	args := make([]any, 0, len(networks))
	for _, n := range networks {
		args = append(args, n)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT it.blob_ref, it.ts FROM most_item it JOIN most_account a ON a.id = it.account_id
		WHERE it.kind = 'email' AND it.from_me = 0 AND it.blob_ref <> '' AND a.network IN (`+placeholders(len(networks))+`)
		ORDER BY it.ts`, args...)
	if err != nil {
		return err
	}
	type row struct {
		ref string
		ts  int64
	}
	var all []row
	for rows.Next() {
		var r row
		if err = rows.Scan(&r.ref, &r.ts); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, r := range all {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = fn(r.ref, r.ts); err != nil {
			return err
		}
	}
	return nil
}
