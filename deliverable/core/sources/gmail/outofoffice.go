package gmail

import (
	"context"
	"time"

	"most/core/autoreply"
	"most/core/people"
)

// oooNow is the clock that decides whether a status has already lapsed; tests replace it.
var oooNow = time.Now

// recordOutOfOffice sets the sender's out-of-office status from an auto-reply (email.md
// "Auto-replies and out of office"). The status belongs to the sender's email identity on this
// account; a later normal email leaves it to lapse at its expiry. Nothing is sent.
func (a *Account) recordOutOfOffice(ctx context.Context, fromAddr, subject, text string, sent time.Time) {
	addr := people.NormalizeEmail(fromAddr)
	if addr == "" || sent.IsZero() {
		return
	}
	status, ok := autoreply.OutOfOffice(subject, text, sent)
	if !ok || !status.Expires.After(oooNow()) {
		return
	}
	changed, err := a.opts.Store.RecordProfileAbout(ctx, a.opts.AccountID, a.opts.Provider.Network,
		[]string{addr}, status.Text, sent.UnixMilli(), status.Expires.UnixMilli())
	if err != nil {
		a.log.Warn().Err(err).Msg("Failed to keep an out-of-office status")
		return
	}
	if changed && a.opts.Sink != nil {
		if receiver, ok := a.opts.Sink.(interface{ ProfileAboutChanged() }); ok {
			receiver.ProfileAboutChanged()
		}
	}
}
