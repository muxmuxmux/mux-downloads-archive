package loginbundle

// Treatment is what happens to one account type's sign-in when the phone exports a sign-in file
// (data-exports.md "Sign-ins between devices").
type Treatment string

const (
	// Copy: the credential may be used by both devices at once; the file carries it.
	Copy Treatment = "copy"
	// Link: the other device signs in as a new device or session; nothing is copied.
	Link Treatment = "link"
	// Reauth: the credential rotates or is bound to one session; the other device signs in again.
	Reauth Treatment = "reauth"
	// PhoneOnly: the account cannot run on a second device beside the phone, or is a phone source.
	PhoneOnly Treatment = "phone_only"
	// Never: a device identity or local key; never shown or moved.
	Never Treatment = "never"
)

// Kind is one copyable credential type in the file.
type Kind string

const (
	KindGmail         Kind = "gmail_app_password"
	KindIncomingMail  Kind = "incoming_mail"
	KindGitHubToken   Kind = "github_token"
	KindGitHubClient  Kind = "github_oauth_client_id"
	KindOutlookClient Kind = "outlook_oauth_client_id"
	KindTelegramApp   Kind = "telegram_app"
	KindTrackingKey   Kind = "tracking_key"
	KindSafeBrowsing  Kind = "safebrowsing_key"
	KindGiphy         Kind = "giphy_key"
	KindSlack         Kind = "slack_session"
)

// Kinds lists every kind this version can restore.
var Kinds = []Kind{KindGmail, KindIncomingMail, KindGitHubToken, KindGitHubClient, KindOutlookClient,
	KindTelegramApp, KindTrackingKey, KindSafeBrowsing, KindGiphy, KindSlack}

// networkTreatment classifies each account network. Every network the core registers and every
// native account network must appear here; the tests enforce it.
var networkTreatment = map[string]Treatment{
	// Static passwords and tokens.
	"gmail":  Copy,
	"imap":   Copy,
	"pop3":   Copy,
	"github": Copy,
	// A Slack browser session (token and d cookie) is used by many clients at once.
	"slack": Copy,
	// A second session of its own: E2EE device identities, MTProto auth keys, browser cookies.
	"telegram":   Link,
	"signal":     Link,
	"whatsapp":   Link,
	"messenger":  Link,
	"instagram":  Link,
	"googlechat": Link,
	"discord":    Link,
	"twitter":    Link,
	"x":          Link,
	"linkedin":   Link,
	"reddit":     Link,
	"matrix":     Link,
	"xmpp":       Link,
	"irc":        Link,
	// Rotating or session-bound refresh tokens.
	"outlook": Reauth,
	"muxai":   Reauth,
	"steam":   Reauth,
	"zoom":    Reauth,
	// One active session, or a phone system source.
	"gmessages":      PhoneOnly,
	"line":           PhoneOnly,
	"androidsms":     PhoneOnly,
	"androidcalllog": PhoneOnly,
	"devicecontacts": PhoneOnly,
	"devicecalendar": PhoneOnly,
	// Device identities, local data and provider browser sessions.
	"kdeconnect":   Never,
	"localsend":    Never,
	"bitchat":      Never,
	"quickshare":   Never,
	"bonjour":      Never,
	"gphotos":      Never,
	"fbexport":     Never,
	"igexport":     Never,
	"tracking":     Never,
	"calendarfeed": Never,
	"imessage":     Never,
}

// TreatmentOf returns how network's sign-ins are handled. An unknown network is never copied.
func TreatmentOf(network string) (Treatment, bool) {
	t, ok := networkTreatment[network]
	if !ok {
		return Link, false
	}
	return t, true
}

// Classified lists every network the table covers.
func Classified() map[string]Treatment {
	out := make(map[string]Treatment, len(networkTreatment))
	for k, v := range networkTreatment {
		out[k] = v
	}
	return out
}
