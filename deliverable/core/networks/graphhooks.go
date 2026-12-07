package networks

import (
	"context"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// Graph's reads through the connectors' own clients (graph.md "Telegram stories and birthdays",
// "Stories and statuses"). Each network file fills its hooks in init, so a build without that
// network leaves them nil. Upstream code is never changed.

// TelegramStory is one active story of a contact.
type TelegramStoryUpdate struct {
	Story     TelegramStory
	MaxReadID int
}

type TelegramStory struct {
	KnownOnly bool
	MaxReadID int
	UserID    int64
	// AccessHash addresses the user in a later Mark seen.
	AccessHash int64
	StoryID    int
	Date       int64 // ms
	Expire     int64 // ms
	Deleted    bool
	Stub       bool
	Caption    string
	Mime       string
	// Data is the photo or video, empty when it was too large or failed to download.
	Data []byte
}

// TelegramCalls counts the requests one fetch made, for its log line.
type TelegramCalls struct {
	Partial   bool // incomplete coverage, including skipped story IDs
	Lists     int  // stories.getAllStories pages
	Downloads int  // story files downloaded (each a few upload.getFile chunks)
}

// TelegramBirthday is one contact's birthday as Telegram shares it.
type TelegramBirthday struct {
	UserID int64
	Day    int
	Month  int
	Year   int // 0 when not shared
}

type WhatsAppStoryReceipt string

const (
	WhatsAppReceiptSubmitted      WhatsAppStoryReceipt = "submitted"
	WhatsAppReceiptPrivate        WhatsAppStoryReceipt = "submitted_privately"
	WhatsAppReceiptUnavailable    WhatsAppStoryReceipt = "unavailable"
	WhatsAppReceiptDisconnected   WhatsAppStoryReceipt = "disconnected"
	WhatsAppReceiptPrivacyUnknown WhatsAppStoryReceipt = "privacy_unavailable"
	WhatsAppReceiptUnconfirmed    WhatsAppStoryReceipt = "unconfirmed"
	WhatsAppReceiptWithheld       WhatsAppStoryReceipt = "withheld"
)

// StoryReceiptPermit confirms local policy and reserves the exact attempt immediately before a provider write.
type StoryReceiptPermit func() bool

// GraphHooks are Graph's reads and its one explicit write (Mark seen).
type GraphHooks struct {
	// TelegramStories lists the contacts' active stories with stories.getAllStories (a few pages at
	// most, no per-contact calls) and downloads the media of at most maxDownloads stories not
	// [known] ("<user>:<story>"), up to maxBytes each.
	TelegramStories   func(ctx context.Context, login *bridgev2.UserLogin, maxBytes, maxDownloads int, known map[string]bool) ([]TelegramStory, TelegramCalls, error)
	TelegramLoadStory func(context.Context, *bridgev2.UserLogin, int64, int64, int, int) (*TelegramStory, error)
	// TelegramBirthdays lists the contacts' birthdays near today.
	TelegramBirthdays func(ctx context.Context, login *bridgev2.UserLogin) ([]TelegramBirthday, error)
	// TelegramMarkStorySeen marks a user's stories seen up to storyID, after the permit.
	TelegramMarkStorySeen func(ctx context.Context, login *bridgev2.UserLogin, userID, accessHash int64, storyID int, permit StoryReceiptPermit) error
	// FloodWait reports how long Telegram asked the client to wait, when err is a flood wait.
	FloodWait func(err error) (time.Duration, bool)
	// WhatsAppMarkStatusSeen sends the read receipt for one status after the permit.
	WhatsAppMarkStatusSeen func(ctx context.Context, login *bridgev2.UserLogin, msgID networkid.MessageID, permit StoryReceiptPermit) WhatsAppStoryReceipt
}

// Graph holds the hooks.
var Graph GraphHooks
