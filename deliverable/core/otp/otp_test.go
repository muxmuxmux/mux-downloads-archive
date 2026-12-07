package otp

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

type corpusCase struct {
	Name          string `json:"name"`
	Network       string `json:"network"`
	Title         string `json:"title"`
	Sender        string `json:"sender"`
	SenderName    string `json:"sender_name"`
	Subject       string `json:"subject"`
	Text          string `json:"text"`
	Code          string `json:"code"`
	Issuer        string `json:"issuer"`
	Display       string `json:"display"`
	ExpiresIn     int    `json:"expires_in"`
	Confidence    string `json:"confidence"`
	TelegramLogin bool   `json:"telegram_login"`
}

// TestCorpus runs every case of testdata/corpus.jsonl: real phrasing in several languages and the
// false positives (amounts, dates, phones, order and tracking numbers) that must find nothing.
func TestCorpus(t *testing.T) {
	f, err := os.Open("testdata/corpus.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	n := 0
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var c corpusCase
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatalf("line %d: %v", n+1, err)
		}
		n++
		t.Run(c.Name, func(t *testing.T) {
			got := Detect(Input{Text: c.Text, Subject: c.Subject, Sender: c.Sender, SenderName: c.SenderName,
				Network: c.Network, Title: c.Title})
			if c.Code == "" {
				if got != nil {
					t.Fatalf("want no code, got %q (%s)", got.Value, got.Confidence)
				}
				return
			}
			if got == nil {
				t.Fatalf("want %q, got none", c.Code)
			}
			if got.Value != c.Code {
				t.Fatalf("code: want %q, got %q", c.Code, got.Value)
			}
			if c.Issuer != "" && got.Issuer != c.Issuer {
				t.Errorf("issuer: want %q, got %q", c.Issuer, got.Issuer)
			}
			if c.Display != "" && got.Display != c.Display {
				t.Errorf("display: want %q, got %q", c.Display, got.Display)
			}
			if c.ExpiresIn != 0 && got.ExpiresIn != c.ExpiresIn {
				t.Errorf("expires_in: want %d, got %d", c.ExpiresIn, got.ExpiresIn)
			}
			if c.Confidence != "" && got.Confidence != c.Confidence {
				t.Errorf("confidence: want %s, got %s", c.Confidence, got.Confidence)
			}
			if got.TelegramLogin != c.TelegramLogin {
				t.Errorf("telegram_login: want %v, got %v", c.TelegramLogin, got.TelegramLogin)
			}
		})
	}
	if n < 30 {
		t.Fatalf("corpus has only %d cases", n)
	}
}

func TestEmpty(t *testing.T) {
	if Detect(Input{}) != nil || Detect(Input{Text: "hello"}) != nil {
		t.Fatal("found a code in nothing")
	}
}

func TestNormalize(t *testing.T) {
	got := Detect(Input{Network: "gmessages", Title: "Bank", Text: "Your code: 123–456​"})
	if got == nil || got.Value != "123456" {
		t.Fatalf("got %+v", got)
	}
}
