//go:build !no_slack

package networks

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// slackPageHarness runs an extract_js in node against a fake page: the page starts without a head
// or body (the web view injects at document start), then fires DOMContentLoaded. It prints what the
// script resolved, rejected or navigated to.
const slackPageHarness = `
const fs = require("fs")
const [script, pagePath] = process.argv.slice(2)
const page = JSON.parse(fs.readFileSync(pagePath, "utf8"))
const js = fs.readFileSync(script, "utf8")
const out = { navigated: null, result: null, error: null, appended: 0, clicked: false }
const listeners = {}
const url = new URL(page.url)
global.window = global
global.location = {
	host: url.host, pathname: url.pathname, search: url.search, href: page.url,
}
Object.defineProperty(global.location, "href", {
	get: () => page.url,
	set: v => { out.navigated = v; finish() },
})
const node = () => ({ append: () => { out.appended++ } })
const links = (page.links || []).map(l => ({
	textContent: l.text,
	getAttribute: name => name === "href" ? l.href : null,
	click: () => { out.clicked = true },
}))
global.document = {
	head: null, body: null,
	documentElement: { innerHTML: page.html || "" },
	createElement: () => ({ style: {}, append: () => {} }),
	addEventListener: (name, fn) => { (listeners[name] = listeners[name] || []).push(fn) },
	querySelector: sel => sel === ".p-ssb_redirect__body" && page.marked ? { querySelector: () => links[0] } : null,
	querySelectorAll: () => links,
}
global.addEventListener = (name, fn) => { (listeners[name] = listeners[name] || []).push(fn) }
global.localStorage = page.localStorage || {}
global.boot_data = page.boot_data
const realSetInterval = setInterval
global.setInterval = (fn) => realSetInterval(fn, 5)
function finish() {
	process.stdout.write(JSON.stringify(out))
	process.exit(0)
}
try {
	Promise.resolve(eval("(" + js + ")")).then(r => { out.result = r; finish() }, e => { out.error = String(e && e.message || e); finish() })
} catch (e) {
	out.error = "sync: " + e.message
	finish()
}
setTimeout(() => {
	document.head = node()
	document.body = node()
	for (const fn of listeners.DOMContentLoaded || []) fn()
}, 20)
setTimeout(finish, 1500)
`

type slackPage struct {
	URL          string              `json:"url"`
	HTML         string              `json:"html,omitempty"`
	Marked       bool                `json:"marked,omitempty"`
	Links        []map[string]string `json:"links,omitempty"`
	LocalStorage map[string]string   `json:"localStorage,omitempty"`
	BootData     map[string]string   `json:"boot_data,omitempty"`
}

type slackPageResult struct {
	Navigated *string           `json:"navigated"`
	Result    map[string]string `json:"result"`
	Error     *string           `json:"error"`
	Appended  int               `json:"appended"`
	Clicked   bool              `json:"clicked"`
}

func runSlackPage(t *testing.T, js string, page slackPage) slackPageResult {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	harness, script, pagePath := filepath.Join(dir, "harness.js"), filepath.Join(dir, "extract.js"), filepath.Join(dir, "page.json")
	pageJSON, _ := json.Marshal(page)
	for path, data := range map[string]string{harness: slackPageHarness, script: js, pagePath: string(pageJSON)} {
		if err = os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := exec.Command(node, harness, script, pagePath).Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	t.Logf("page %s: %s", page.URL, raw)
	var res slackPageResult
	if err = json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("harness output %q: %v", raw, err)
	}
	return res
}

// TestSlackBrowserStepThroughSSBRedirect walks the Browser step through Slack's "Launching
// <workspace>" page to the web client, as after a Google sign-in (chat-networks.md "Slack").
func TestSlackBrowserStepThroughSSBRedirect(t *testing.T) {
	js := SlackDOMReady(SlackTokenExtractJS)
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}

	// The launch page with its "use Slack in your browser" link continues to the web client.
	res := runSlackPage(t, js, slackPage{
		URL:   "https://initech-inc.slack.com/ssb/redirect",
		Links: []map[string]string{{"text": "Open Slack", "href": "slack://open?team=T0INITECH1"}, {"text": "use Slack in your browser", "href": "https://app.slack.com/client/T0INITECH1"}},
	})
	if str(res.Navigated) != "https://app.slack.com/client/T0INITECH1" || res.Error != nil {
		t.Errorf("launch page with link: %+v", res)
	}

	// Without a usable link, the team ID in the page opens the web client directly.
	res = runSlackPage(t, js, slackPage{
		URL:   "https://initech-inc.slack.com/ssb/redirect",
		HTML:  `<script>var cfg = {"team_id":"T0INITECH1","name":"Initech Team"}</script>`,
		Links: []map[string]string{{"text": "Open Slack", "href": "slack://open"}},
	})
	if str(res.Navigated) != "https://app.slack.com/client/T0INITECH1" || res.Error != nil {
		t.Errorf("launch page without link: %+v", res)
	}

	// With nothing to go on, it opens the web client, which picks the workspace.
	res = runSlackPage(t, js, slackPage{URL: "https://initech-inc.slack.com/ssb/redirect"})
	if str(res.Navigated) != "https://app.slack.com/client" || res.Error != nil {
		t.Errorf("bare launch page: %+v", res)
	}

	// The web client yields the token of the workspace it has open.
	config := `{"lastActiveTeamId":"T0OTHER01","teams":{"T0OTHER01":{"token":"xoxc-other"},"T0INITECH1":{"token":"xoxc-initech"}}}`
	res = runSlackPage(t, js, slackPage{
		URL:          "https://app.slack.com/client/T0INITECH1/C0123",
		LocalStorage: map[string]string{"localConfig_v2": config},
	})
	if res.Result["auth_token"] != "xoxc-initech" || res.Navigated != nil || res.Error != nil {
		t.Errorf("web client: %+v", res)
	}

	// A page's boot_data serves when local storage has no token.
	res = runSlackPage(t, js, slackPage{
		URL:      "https://initech-inc.slack.com/messages",
		BootData: map[string]string{"api_token": "xoxc-boot", "team_id": "T0INITECH1"},
	})
	if res.Result["auth_token"] != "xoxc-boot" || res.Error != nil {
		t.Errorf("boot_data: %+v", res)
	}

	// The sign-in page itself waits, without errors or navigation.
	res = runSlackPage(t, js, slackPage{URL: "https://slack.com/signin"})
	if res.Result != nil || res.Navigated != nil || res.Error != nil {
		t.Errorf("sign-in page: %+v", res)
	}
}

// TestSlackCaptchaWaitsForTheDOM: a CAPTCHA script that appends to document.head and body runs only
// once they exist, instead of failing with "Cannot read properties of null (reading 'append')".
func TestSlackCaptchaWaitsForTheDOM(t *testing.T) {
	captcha := `new Promise(resolve => {
		document.head.append(document.createElement("script"))
		document.body.append(document.createElement("div"))
		resolve({ captcha_token: "solved" })
	})`
	res := runSlackPage(t, SlackDOMReady(captcha), slackPage{URL: "https://slack.com/signin"})
	if res.Error != nil || res.Result["captcha_token"] != "solved" || res.Appended != 2 {
		t.Errorf("captcha: %+v", res)
	}
	// Unwrapped, the same script fails at document start: the failure the wrapper prevents.
	res = runSlackPage(t, captcha, slackPage{URL: "https://slack.com/signin"})
	if res.Error == nil {
		t.Errorf("unwrapped captcha did not fail: %+v", res)
	}
}
