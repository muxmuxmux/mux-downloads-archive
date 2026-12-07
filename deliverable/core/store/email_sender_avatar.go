package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
)

// selectedEmailSenderLogoSQL returns the already selected avatar only when it is also cached
// public logo art for this exact authenticated sender. The caller proves the identity is the
// From of a visible message. i and p are the sender identity and its canonical person.
var selectedEmailSenderLogoSQL = `(
	SELECT logo.blob
	FROM most_sender_auth auth
	JOIN most_sender_logo logo ON logo.org_domain = auth.org_domain
	LEFT JOIN most_domain_auth domain ON domain.org_domain = auth.org_domain
	WHERE auth.address = LOWER(i.native_id) AND auth.ts > 0
		AND (auth.result = 'pass' OR (auth.result = '` + AuthDKIMPass + `' AND logo.kind = 'favicon'))
		AND logo.blob = p.avatar AND logo.status = 'ok' AND logo.blob <> ''
		AND COALESCE(domain.result, '') <> 'fail'
		AND (COALESCE(domain.last_fail_ts, 0) = 0 OR
			domain.last_fail_ts <= CAST(strftime('%s', 'now') AS INTEGER) * 1000 - ` + strconv.FormatInt(RecentFailMS, 10) + `)
		AND (
			(logo.kind = 'bimi' AND NOT EXISTS (
				SELECT 1 FROM most_pref WHERE scope = '' AND key = 'logos.bimi' AND value = '0'
			)) OR (logo.kind = 'favicon' AND (
				NOT EXISTS (SELECT 1 FROM most_pref WHERE scope = '' AND key = 'logos.favicon' AND value = '0')
				OR 'favicon' = (
					SELECT CASE WHEN json_valid(pref.value) THEN json_extract(pref.value, '$.logo') END
					FROM most_person_identity pi
					JOIN most_identity member ON member.id = pi.identity_id
					JOIN most_pref pref ON pref.scope = 'person:' || member.network || '/' || member.native_id
					WHERE pi.person_id = p.id AND pref.key = 'photo' AND pref.value <> ''
					ORDER BY pref.updated_ts DESC, member.network, member.native_id LIMIT 1
				)
			))
		)
	LIMIT 1
)`

// emailSenderAvatarSQL keeps canonical portraits but requires the exact From address to
// authenticate a website icon or BIMI logo. A public recipient picture is not From evidence.
var emailSenderAvatarSQL = `CASE WHEN EXISTS (
	SELECT 1 FROM most_sender_logo logo WHERE logo.blob = p.avatar AND logo.blob <> ''
	) AND NOT EXISTS (
		SELECT 1 FROM most_person_identity pi JOIN most_identity member ON member.id = pi.identity_id
		WHERE pi.person_id = p.id AND (member.avatar = p.avatar OR EXISTS (
			SELECT 1 FROM most_pref pref
			WHERE pref.scope = 'person:' || member.network || '/' || member.native_id
				AND pref.key = 'photo'
				AND CASE WHEN json_valid(pref.value) THEN json_extract(pref.value, '$.blob') END = p.avatar
		))
	) THEN ` + selectedEmailSenderLogoSQL + ` ELSE p.avatar END`

func (s *Store) EmailSenderAvatarOfIdentity(ctx context.Context, identityID int64) (string, error) {
	var avatar string
	err := s.queryer().QueryRowContext(ctx, `
		SELECT COALESCE(`+emailSenderAvatarSQL+`, '')
		FROM most_identity i
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person p ON p.id = pi.person_id
		WHERE i.id = ?`, identityID).Scan(&avatar)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return avatar, err
}

// ScopedEmailSenderLogo returns the sender's canonical person and already selected public logo.
// A scoped reader must independently verify the visible message's exact sender.
func (s *Store) ScopedEmailSenderLogo(ctx context.Context, identityID int64, address string) (personID int64, avatar string, err error) {
	err = s.queryer().QueryRowContext(ctx, `
		SELECT p.id, COALESCE(`+selectedEmailSenderLogoSQL+`, '')
		FROM most_identity i
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
		WHERE i.id = ? AND LOWER(i.native_id) = ?`, identityID, address).Scan(&personID, &avatar)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return personID, avatar, err
}
