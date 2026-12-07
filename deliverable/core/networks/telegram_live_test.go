//go:build !no_telegram

package networks

import (
	"context"
	"reflect"
	"testing"
	"time"

	telegram "go.mau.fi/mautrix-telegram/pkg/connector"
	gotd "go.mau.fi/mautrix-telegram/pkg/gotd/telegram"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
)

// TestTelegramUpdateHandlerField guards the reflection in gotdHandlerField against an upstream
// rename.
func TestTelegramUpdateHandlerField(t *testing.T) {
	f, ok := reflect.TypeOf(gotd.Client{}).FieldByName("updateHandler")
	if !ok || f.Type != reflect.TypeOf((*gotd.UpdateHandler)(nil)).Elem() {
		t.Fatalf("gotd Client.updateHandler is %v (found %v); update gotdHandlerField", f.Type, ok)
	}
	if gotdHandlerField(nil) != nil {
		t.Fatal("no client should give no field")
	}
}

func geoLive(id, date, edit, period int, point bool) *tg.Message {
	m := &tg.Message{ID: id, Date: date, PeerID: &tg.PeerUser{UserID: 42}}
	media := &tg.MessageMediaGeoLive{Period: period, Geo: &tg.GeoPointEmpty{}}
	if point {
		media.Geo = &tg.GeoPoint{Lat: 48.144, Long: 17.1078}
	}
	m.SetMedia(media)
	if edit != 0 {
		m.SetEditDate(edit)
	}
	return m
}

func TestTelegramLiveOf(t *testing.T) {
	e, ok := telegramLiveOf(geoLive(7, 1000, 1060, 900, true), "login")
	if !ok || e.MessageID != "7" || e.Lat != 48.144 || e.Lng != 17.1078 || e.Stopped ||
		!e.Updated.Equal(time.Unix(1060, 0)) || !e.Until.Equal(time.Unix(1900, 0)) {
		t.Fatalf("an update: %+v", e)
	}
	if len(e.Receivers) != 2 || e.Receivers[0] != "login" {
		t.Fatalf("receivers %v", e.Receivers)
	}
	// Stopped: Telegram ends the period at the edit.
	if e, _ = telegramLiveOf(geoLive(7, 1000, 1300, 300, true), "login"); !e.Stopped {
		t.Fatalf("a stopped share: %+v", e)
	}
	if e, _ = telegramLiveOf(geoLive(7, 1000, 1060, 900, false), "login"); !e.Stopped {
		t.Fatalf("no point: %+v", e)
	}
	// Until stopped: no end time.
	if e, _ = telegramLiveOf(geoLive(7, 1000, 0, telegramLiveForever, true), "login"); !e.Until.IsZero() || e.Stopped {
		t.Fatalf("forever: %+v", e)
	}
	plain := &tg.Message{ID: 8, Date: 1000, PeerID: &tg.PeerUser{UserID: 42}}
	plain.SetMedia(&tg.MessageMediaGeo{Geo: &tg.GeoPoint{Lat: 48.144, Long: 17.1078}})
	if _, ok = telegramLiveOf(plain, "login"); ok {
		t.Fatal("a static location read as live")
	}
	ch := geoLive(9, 1000, 0, 900, true)
	ch.PeerID = &tg.PeerChannel{ChannelID: 555}
	if e, _ = telegramLiveOf(ch, "login"); e.MessageID != "555.9" {
		t.Fatalf("channel message ID %q", e.MessageID)
	}
}

type recordingHandler struct{ got []tg.UpdatesClass }

func (r *recordingHandler) Handle(_ context.Context, u tg.UpdatesClass) error {
	r.got = append(r.got, u)
	return nil
}

// The tee hands every update on unchanged and reads only the live locations.
func TestLiveTeePassesEverythingOn(t *testing.T) {
	var got []LiveEvent
	SetLiveHandler(func(e LiveEvent) { got = append(got, e) })
	defer SetLiveHandler(func(LiveEvent) {})
	next := &recordingHandler{}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "login"}}
	tee := &liveTee{next: next, login: login}
	text := &tg.Message{ID: 1, Date: 900, PeerID: &tg.PeerUser{UserID: 42}, Message: "hi"}
	batch := &tg.Updates{Updates: []tg.UpdateClass{
		&tg.UpdateNewMessage{Message: text},
		&tg.UpdateEditMessage{Message: geoLive(7, 1000, 1060, 900, true)},
	}}
	short := &tg.UpdateShort{Update: &tg.UpdateEditChannelMessage{Message: geoLive(9, 1000, 1120, 900, true)}}
	for _, u := range []tg.UpdatesClass{batch, short, &tg.UpdatesTooLong{}} {
		if err := tee.Handle(context.Background(), u); err != nil {
			t.Fatal(err)
		}
	}
	if len(next.got) != 3 || next.got[0] != batch || next.got[1] != short {
		t.Fatalf("the connector got %d updates", len(next.got))
	}
	if len(got) != 2 || got[0].MessageID != "7" || got[1].MessageID != "9" || got[0].Login != login {
		t.Fatalf("live events %+v", got)
	}
}

func TestTeeInstallsOnce(t *testing.T) {
	cli := gotd.NewClient(1, "hash", gotd.Options{UpdateHandler: &recordingHandler{}})
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "login"}}
	teeTelegramUpdates(cli, login, nil)
	teeTelegramUpdates(cli, login, nil)
	h := *gotdHandlerField(cli)
	tee, ok := h.(*liveTee)
	if !ok {
		t.Fatalf("handler is %T", h)
	}
	if _, twice := tee.next.(*liveTee); twice {
		t.Fatal("the tee was installed twice")
	}
	if _, ok = interface{}(&tgConnector{TelegramConnector: &telegram.TelegramConnector{}}).(bridgev2.NetworkConnector); !ok {
		t.Fatal("tgConnector is not a connector")
	}
}

func TestTelegramLivePeriod(t *testing.T) {
	for d, want := range map[time.Duration]int{15 * time.Minute: 900, time.Hour: 3600, 8 * time.Hour: 28800, 20 * time.Minute: 3600, 9 * time.Hour: 28800,
		0: telegramLiveForever} { // Until I stop: Telegram's period with no end
		if got := telegramLivePeriod(d); got != want {
			t.Errorf("%v: %d, want %d", d, got, want)
		}
	}
}

func TestTelegramSentID(t *testing.T) {
	user := &tg.InputPeerUser{UserID: 42}
	if id := telegramSentID(&tg.UpdateShortSentMessage{ID: 12}, user); id != "12" {
		t.Fatalf("short: %q", id)
	}
	ch := &tg.InputPeerChannel{ChannelID: 555}
	res := &tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateMessageID{ID: 13}}}
	if id := telegramSentID(res, ch); id != "555.13" {
		t.Fatalf("channel: %q", id)
	}
	res = &tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateNewMessage{Message: geoLive(14, 1000, 0, 900, true)}}}
	if id := telegramSentID(res, user); id != "14" {
		t.Fatalf("new message: %q", id)
	}
}
