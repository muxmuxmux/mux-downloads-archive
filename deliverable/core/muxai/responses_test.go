package muxai

import (
	"strings"
	"testing"
)

func TestSubscriptionPreviewOmitsRejectedFields(t *testing.T) {
	p := &Responses{Endpoint: Endpoint{SubscriptionPreview: true}}
	b := p.body(Request{Instructions: "host", Model: "m", MaxOutput: 500, Items: []Item{{ID: "u", Kind: KindUser, Trust: TrustUserInstruction, Text: "hi"}}})
	for _, k := range []string{"max_output_tokens", "temperature", "top_p", "truncation", "metadata", "user", "previous_response_id"} {
		if _, ok := b[k]; ok {
			t.Errorf("%s sent to the subscription preview", k)
		}
	}
	if b["store"] != false || b["stream"] != true || b["instructions"] != "host" {
		t.Fatalf("body %v", b)
	}
	if s := mustJSON(b["input"]); strings.Contains(s, `"role":"system"`) || strings.Contains(s, `"role":"developer"`) {
		t.Fatal("system-role item sent")
	}
}
