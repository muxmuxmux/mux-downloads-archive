package api

import (
	"strings"
	"testing"

	"maunium.net/go/mautrix/event"
)

func TestMediaContent(t *testing.T) {
	c, sticker, err := mediaContent(&mediaParams{Kind: "image", Name: "view.jpg", Mime: "image/jpeg", Caption: " nice view "}, 10)
	if err != nil || sticker || c.MsgType != event.MsgImage || c.Body != "nice view" || c.FileName != "view.jpg" || c.Info.Size != 10 {
		t.Fatalf("photo content = %+v, %v", c, err)
	}
	c, _, _ = mediaContent(&mediaParams{Kind: "voice", Mime: "audio/ogg; codecs=opus", DurationMS: 4200, Caption: "ignored"}, 10)
	if c.MSC3245Voice == nil || c.MSC1767Audio == nil || c.MSC1767Audio.Duration != 4200 || c.FileName != "" || c.MSC1767Audio.Waveform == nil {
		t.Fatalf("voice content = %+v", c)
	}
	if c.GetCapMsgType() != event.CapMsgVoice {
		t.Fatalf("voice note checked as %s", c.GetCapMsgType())
	}
	if c.Body != "Voice message.ogg" {
		t.Fatalf("ogg voice body = %q", c.Body)
	}
	c, _, _ = mediaContent(&mediaParams{Kind: "voice", Mime: "audio/mp4", DurationMS: 4200}, 10)
	if c.Body != "Voice message.m4a" || c.Info.MimeType != "audio/mp4" || c.GetCapMsgType() != event.CapMsgVoice {
		t.Fatalf("mp4 voice content = %+v", c)
	}
	c, _, _ = mediaContent(&mediaParams{Kind: "gif", Mime: "video/mp4", Name: "a.mp4"}, 10)
	if c.GetCapMsgType() != event.CapMsgGIF {
		t.Fatalf("mp4 gif checked as %s", c.GetCapMsgType())
	}
	if _, sticker, _ = mediaContent(&mediaParams{Kind: "sticker", Mime: "image/webp"}, 10); !sticker {
		t.Fatal("sticker not sent as m.sticker")
	}
	if _, _, err = mediaContent(&mediaParams{Kind: "hologram"}, 10); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

// TestCheckMedia follows a WhatsApp-like feature set: photo captions, voice only as Ogg Opus.
func TestCheckMedia(t *testing.T) {
	caps := &event.RoomFeatures{File: event.FileFeatureMap{
		event.MsgImage: {MimeTypes: map[string]event.CapabilitySupportLevel{"image/jpeg": 2, "image/gif": event.CapLevelRejected},
			Caption: event.CapLevelFullySupported, MaxSize: 100},
		event.CapMsgVoice: {MimeTypes: map[string]event.CapabilitySupportLevel{"audio/ogg; codecs=opus": 2},
			Caption: event.CapLevelDropped},
	}}
	f := &Features{Media: mediaFeatures(caps)}
	if f.Media.Kinds["video"] != nil || f.Media.Location {
		t.Fatalf("features offer what the network lacks: %+v", f.Media)
	}
	cases := []struct {
		p       mediaParams
		size    int64
		caption bool
		err     string
	}{
		{mediaParams{Kind: "image", Mime: "image/jpeg"}, 50, true, ""},
		{mediaParams{Kind: "image", Mime: "image/jpeg"}, 500, false, "larger"},
		{mediaParams{Kind: "image", Mime: "image/gif"}, 50, false, "does not take image/gif"},
		{mediaParams{Kind: "video", Mime: "video/mp4"}, 50, false, "does not take videos"},
		{mediaParams{Kind: "voice", Mime: "audio/ogg; codecs=opus"}, 50, false, ""},
		{mediaParams{Kind: "voice", Mime: "audio/ogg"}, 50, true, "captions"},
	}
	for _, tc := range cases {
		err := checkMedia(f, &tc.p, tc.size, tc.caption)
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s %s: err = %v, want %q", tc.p.Kind, tc.p.Mime, err, tc.err)
		}
	}
}
