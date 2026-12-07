package store

import (
	"context"
	"strings"
)

// One-time code state (data-model.md "One-time codes"): the user's Not a code rules and the recent
// detections. A detection keeps only a masked code.

// OTPRule is one Not a code rule.
type OTPRule struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"` // sender, domain, subject or chat
	Value     string `json:"value"`
	Label     string `json:"label,omitempty"`
	CreatedTS int64  `json:"created_ts"`
}

// OTPDetection is one code that was offered.
type OTPDetection struct {
	ID             int64  `json:"id"`
	ItemID         int64  `json:"item_id"`
	ConversationID int64  `json:"conversation_id"`
	Network        string `json:"network"`
	Sender         string `json:"sender,omitempty"`
	SenderName     string `json:"sender_name,omitempty"`
	Subject        string `json:"subject,omitempty"`
	Masked         string `json:"masked"`
	Why            string `json:"why"`
	Score          int    `json:"score"`
	TS             int64  `json:"ts"`
}

// OTPRecentLimit is how many detections are kept.
const OTPRecentLimit = 20

// AddOTPRule stores a rule; an existing rule of the same kind and value only gets the new label.
func (s *Store) AddOTPRule(ctx context.Context, kind, value, label string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO most_otp_rule (kind, value, label, created_ts) VALUES (?, ?, ?, ?)
		ON CONFLICT (kind, value) DO UPDATE SET label = excluded.label`, kind, strings.TrimSpace(value), label, now())
	return err
}

// DeleteOTPRule deletes a rule.
func (s *Store) DeleteOTPRule(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM most_otp_rule WHERE id = ?`, id)
	return err
}

// OTPRules lists the rules, newest first.
func (s *Store) OTPRules(ctx context.Context) ([]OTPRule, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, kind, value, label, created_ts FROM most_otp_rule ORDER BY created_ts DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OTPRule{}
	for rows.Next() {
		var r OTPRule
		if err := rows.Scan(&r.ID, &r.Kind, &r.Value, &r.Label, &r.CreatedTS); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddOTPDetection records an offered code and keeps only the latest OTPRecentLimit.
func (s *Store) AddOTPDetection(ctx context.Context, d *OTPDetection) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO most_otp_detection (item_id, conversation_id, network, sender, sender_name,
		subject, masked, why, score, ts) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, d.ItemID, d.ConversationID, d.Network, d.Sender,
		d.SenderName, d.Subject, d.Masked, d.Why, d.Score, d.TS)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM most_otp_detection WHERE id NOT IN
		(SELECT id FROM most_otp_detection ORDER BY ts DESC, id DESC LIMIT ?)`, OTPRecentLimit)
	return err
}

// OTPDetections lists the recent detections, newest first.
func (s *Store) OTPDetections(ctx context.Context) ([]OTPDetection, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, item_id, conversation_id, network, sender, sender_name, subject, masked,
		why, score, ts FROM most_otp_detection ORDER BY ts DESC, id DESC LIMIT ?`, OTPRecentLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OTPDetection{}
	for rows.Next() {
		var d OTPDetection
		if err := rows.Scan(&d.ID, &d.ItemID, &d.ConversationID, &d.Network, &d.Sender, &d.SenderName, &d.Subject,
			&d.Masked, &d.Why, &d.Score, &d.TS); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
