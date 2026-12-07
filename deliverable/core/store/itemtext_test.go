package store

import (
	"context"
	"testing"
)

func TestItemTextsAndPrefs(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	convID, _, err := s.EnsureConversation(ctx, "!room:most.local", "telegram:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	voice := &Item{AccountID: "telegram:1", ConversationID: convID, Kind: "message", NativeID: "$voice", TS: 10, Summary: "Voice message"}
	text := &Item{AccountID: "telegram:1", ConversationID: convID, Kind: "message", NativeID: "$text", TS: 20, Summary: "Ahoj"}
	for _, it := range []*Item{voice, text} {
		if _, err = s.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}

	if _, err = s.PutItemText(ctx, &ItemText{ItemID: voice.ID, Kind: "bogus", Text: "x"}); err == nil {
		t.Error("an unknown kind is rejected")
	}
	if _, err = s.PutItemText(ctx, &ItemText{ItemID: 999, Kind: "transcript", Text: "x"}); err == nil {
		t.Error("an unknown item is rejected")
	}
	got, err := s.PutItemText(ctx, &ItemText{ItemID: voice.ID, Kind: "transcript", Lang: "cs", Text: "Ahoj jak se máš", Engine: "whisper/base"})
	if err != nil || got != convID {
		t.Fatalf("put transcript: %d %v", got, err)
	}
	// A new transcript of the same item replaces the old one.
	if _, err = s.PutItemText(ctx, &ItemText{ItemID: voice.ID, Kind: "transcript", Lang: "sk", Text: "Ahoj, ako sa máš", Engine: "whisper/small"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.PutItemText(ctx, &ItemText{ItemID: text.ID, Kind: "translation", Lang: "en", SourceLang: "sk", Text: "Hi", Engine: "mlkit"}); err != nil {
		t.Fatal(err)
	}
	texts, err := s.ItemTexts(ctx, []int64{voice.ID, text.ID, 12345})
	if err != nil || len(texts) != 2 {
		t.Fatalf("texts: %+v %v", texts, err)
	}
	if tr := texts[0]; tr.ItemID != voice.ID || tr.Lang != "sk" || tr.Text != "Ahoj, ako sa máš" || tr.Engine != "whisper/small" {
		t.Errorf("transcript: %+v", tr)
	}
	if tl := texts[1]; tl.ItemID != text.ID || tl.Kind != "translation" || tl.SourceLang != "sk" || tl.Text != "Hi" {
		t.Errorf("translation: %+v", tl)
	}
	if _, err = s.PutItemText(ctx, &ItemText{ItemID: text.ID, Kind: "transliteration", Lang: "mn", SourceLang: "mn", Text: "сайн", Engine: "rules"}); err != nil {
		t.Errorf("the transliteration kind is stored: %v", err)
	}
	if _, err = s.DeleteItemText(ctx, text.ID, "transliteration"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DeleteItemText(ctx, text.ID, "translation"); err != nil {
		t.Fatal(err)
	}
	if texts, _ = s.ItemTexts(ctx, []int64{text.ID}); len(texts) != 0 {
		t.Errorf("deleted translation still there: %+v", texts)
	}
	if texts, _ = s.ItemTexts(ctx, nil); texts == nil || len(texts) != 0 {
		t.Errorf("no items gives an empty list: %#v", texts)
	}

	scope, err := s.ConversationScope(ctx, convID)
	if err != nil || scope != "conv:!room:most.local" {
		t.Fatalf("scope %q %v", scope, err)
	}
	if global, _ := s.ConversationScope(ctx, 0); global != "" {
		t.Errorf("global scope %q", global)
	}
	if _, err = s.ConversationScope(ctx, 999); err == nil {
		t.Error("an unknown conversation has no scope")
	}
	for _, kv := range [][3]string{{"", "translate.target", "en"}, {scope, "translate.send", "sk"}, {scope, "translate.incoming", "1"}, {scope, "translate.send", "mn"}} {
		if err = s.SetPref(ctx, kv[0], kv[1], kv[2]); err != nil {
			t.Fatal(err)
		}
	}
	prefs, err := s.Prefs(ctx, scope)
	if err != nil || len(prefs) != 2 || prefs["translate.send"] != "mn" || prefs["translate.incoming"] != "1" {
		t.Fatalf("conversation prefs: %v %v", prefs, err)
	}
	if err = s.SetPref(ctx, scope, "translate.incoming", ""); err != nil {
		t.Fatal(err)
	}
	if prefs, _ = s.Prefs(ctx, scope); len(prefs) != 1 {
		t.Errorf("an empty value removes the setting: %v", prefs)
	}
	if prefs, _ = s.Prefs(ctx, ""); prefs["translate.target"] != "en" || len(prefs) != 1 {
		t.Errorf("global prefs: %v", prefs)
	}
	if err = s.SetPref(ctx, "", "", "x"); err == nil {
		t.Error("an empty key is rejected")
	}
}
