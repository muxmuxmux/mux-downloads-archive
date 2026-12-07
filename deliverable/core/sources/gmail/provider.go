package gmail

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"most/core/people"
)

// Provider is the mail service an account runs against (email.md). Gmail has its IMAP extensions
// (thread IDs, labels, All Mail); Outlook has plain IMAP folders, so its threads come from the
// threading headers and only its Inbox and Sent Items are read (email.md, Outlook).
type Provider struct {
	// Network is the account's and its identities' network ("gmail", "outlook").
	Network string
	// Name is the service's name in messages ("Gmail", "Outlook").
	Name string
	// GmailExtensions turns on X-GM-THRID, X-GM-MSGID, X-GM-LABELS and All Mail.
	GmailExtensions bool
	// SMTPStartTLS dials SMTP in the clear and upgrades it with STARTTLS (port 587); otherwise SMTP
	// uses implicit TLS (port 465).
	SMTPStartTLS bool
	// SyncsDrafts reads and writes the server's Drafts mailbox (email.md, Drafts).
	SyncsDrafts bool
}

// GmailProvider is Gmail (email.md, Gmail).
var GmailProvider = Provider{Network: Network, Name: "Gmail", GmailExtensions: true, SyncsDrafts: true}

// OutlookProvider is Outlook over plain IMAP (email.md, Outlook).
var OutlookProvider = Provider{Network: "outlook", Name: "Outlook", SMTPStartTLS: true}

const IMAPNetwork = "imap"
const POP3Network = "pop3"

var IMAPProvider = Provider{Network: IMAPNetwork, Name: "IMAP"}
var POP3Provider = Provider{Network: POP3Network, Name: "POP3"}

func IsGenericMailNetwork(network string) bool {
	return network == IMAPNetwork || network == POP3Network
}

func (a *Account) CanSend() bool {
	return !IsGenericMailNetwork(a.opts.Provider.Network) || a.outgoingSMTP.Load() != nil
}

// ErrNoDraftSync is returned by draft calls on an account whose drafts stay on the device.
var ErrNoDraftSync = errors.New("this account's drafts stay on the device")

// ErrUnsupported is returned for an email action the account's service does not have.
var ErrUnsupported = errors.New("not available on this account")

// initialSent is how many of the newest Sent Items messages a new Outlook account fetches.
const initialSent = 50

// inboxLabel marks a message that is in the Inbox; Outlook messages carry it while the Inbox
// connection sees them, as Gmail's carry it from X-GM-LABELS.
const inboxLabel = `\Inbox`

// sentLabel marks an Outlook message read from Sent Items.
const sentLabel = `\Sent`

// threadKey is the conversation key of a message without Gmail thread IDs (email.md, Outlook,
// Threads): the first References entry, else In-Reply-To, else its own Message-ID.
func threadKey(references []string, inReplyTo, messageID string) string {
	root := ""
	for _, r := range references {
		if r = strings.Trim(strings.TrimSpace(r), "<>"); r != "" {
			root = r
			break
		}
	}
	if root == "" {
		root = strings.Trim(strings.TrimSpace(inReplyTo), "<>")
	}
	if root == "" {
		root = strings.Trim(strings.TrimSpace(messageID), "<>")
	}
	if root == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(root)))
	return "ref-" + hex.EncodeToString(sum[:12])
}

func subjectThreadKey(p *Parsed) string {
	subject := strings.ToLower(strings.Join(strings.Fields(BaseSubject(p.Subject)), " "))
	var addresses []string
	for _, list := range [][]Address{p.From, p.To, p.Cc} {
		for _, a := range list {
			if email := people.NormalizeEmail(a.Addr); email != "" {
				addresses = append(addresses, email)
			}
		}
	}
	if subject == "" || len(addresses) == 0 {
		return ""
	}
	slices.Sort(addresses)
	key := subject + "\x00" + strings.Join(slices.Compact(addresses), "\x00")
	sum := sha256.Sum256([]byte(key))
	return "subject-" + hex.EncodeToString(sum[:12])
}

// Provider is the service the account runs against.
func (a *Account) Provider() Provider { return a.opts.Provider }

// SyncsDrafts reports whether drafts sync with the server (email.md, Drafts).
func (a *Account) SyncsDrafts() bool { return a.opts.Provider.SyncsDrafts }

// Actions lists the actions the account offers, in menu order (email.md, Actions).
func (a *Account) Actions() []string {
	if IsGenericMailNetwork(a.opts.Provider.Network) {
		return []string{ActionRead, ActionUnread, ActionStar, ActionUnstar}
	}
	if a.opts.Provider.GmailExtensions {
		return Actions
	}
	return OutlookActions
}

// OutlookActions are the actions of an account without labels (email.md, Outlook, Actions).
var OutlookActions = []string{ActionArchive, ActionDelete, ActionRead, ActionUnread, ActionStar, ActionUnstar, ActionSpam}
