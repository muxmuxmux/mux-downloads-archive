package networks

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Every linked network declares every capability, Yes or No with a reason, and its row agrees
// with the hooks it registers (networks.md "Capabilities").
func TestEveryNetworkDeclaresEveryCapability(t *testing.T) {
	for _, id := range IDs() {
		n := registry[id]
		if _, ok := declared[id]; !ok {
			t.Errorf("%s has no row in capabilities.go's declared table", id)
			continue
		}
		for name, c := range n.Caps.fields() {
			if c.Reason == "" {
				t.Errorf("%s.%s says neither how nor why not", id, name)
			}
		}
		if (n.Wake != nil) != n.Caps.Wake.Supported {
			t.Errorf("%s: Wake hook set = %v, but Caps.Wake.Supported = %v", id, n.Wake != nil, n.Caps.Wake.Supported)
		}
		// A pull runs the wake check, so a bridge network refreshes exactly when it has one
		// (views.md "What refresh does").
		if (n.Wake != nil) != n.Caps.Refresh.Supported {
			t.Errorf("%s: Wake hook set = %v, but Caps.Refresh.Supported = %v", id, n.Wake != nil, n.Caps.Refresh.Supported)
		}
		if n.Reset != nil && n.Wake == nil {
			t.Errorf("%s registers Reset without Wake: the core resets only logins whose wake check went unanswered, so it would never run", id)
		}
		if (n.Requests != nil || n.AcceptMessageRequest != nil) && !n.Caps.Requests.Supported {
			t.Errorf("%s registers a requests hook but Caps.Requests says No", id)
		}
		if (n.LiveLocation != nil) != n.Caps.LiveLocationSend.Supported {
			t.Errorf("%s: LiveLocation hook set = %v, but Caps.LiveLocationSend.Supported = %v", id, n.LiveLocation != nil, n.Caps.LiveLocationSend.Supported)
		}
		if n.Directory != nil && !n.Caps.Directory.Supported {
			t.Errorf("%s registers a Directory hook but Caps.Directory says No", id)
		}
		checkPresence(t, id, n.Caps)
	}
	for id, row := range sourceCapabilities {
		for name, capability := range row.fields() {
			if capability.Reason == "" {
				t.Errorf("%s.%s has no reason", id, name)
			}
		}
		checkPresence(t, id, row)
	}
	checkPresence(t, "imap/pop3", IncomingMailCapabilities)
	// A row only for a network some build leaves out (Signal without libsignal, Matrix without goolm).
	for id := range declared {
		if _, ok := registry[id]; !ok && id != "signal" && id != "matrix" {
			t.Errorf("declared has a row for %s, which is not a network", id)
		}
	}
}

// The networks whose room features omit typing still declare typing as sent, and only networks
// that send typing are in the override.
func TestTypingWithoutRoomFeatureIsDeclared(t *testing.T) {
	for id := range typingWithoutRoomFeature {
		row, ok := declared[id]
		if !ok || !row.TypingSend.Supported || !strings.Contains(row.TypingSend.Reason, "typingWithoutRoomFeature") {
			t.Errorf("%s is in typingWithoutRoomFeature but its TypingSend row does not say so", id)
		}
	}
	for id, row := range declared {
		if strings.Contains(row.TypingSend.Reason, "typingWithoutRoomFeature") && !typingWithoutRoomFeature[id] {
			t.Errorf("%s names typingWithoutRoomFeature but is not in it", id)
		}
		if row.TypingSend.Supported && !row.TypingReceive.Supported {
			t.Errorf("%s sends typing but declares none received", id)
		}
	}
	for _, id := range []string{"slack", "discord", "x"} {
		if _, ok := registry[id]; ok && !SendsTypingWithoutRoomFeature(id) {
			t.Errorf("%s chats would never send typing", id)
		}
	}
	if SendsTypingWithoutRoomFeature("whatsapp") || SendsTypingWithoutRoomFeature("line") {
		t.Error("the override reaches a network whose room features already decide typing")
	}
}

// The app's NetworkSpecs (deliverable/app/.../NetworkSpecs.kt) lists every bridge network and
// source the core runs, so the UI's per-network tables can't miss one.
func TestAppNetworkSpecsListEveryNetwork(t *testing.T) {
	raw, err := os.ReadFile("../../app/shared/src/commonMain/kotlin/io/most/shared/NetworkSpecs.kt")
	if err != nil {
		t.Skipf("no app sources beside the core: %v", err)
	}
	specs := map[string]bool{}
	for _, m := range regexp.MustCompile(`NetworkSpec\("([a-z0-9]+)"`).FindAllStringSubmatch(string(raw), -1) {
		specs[m[1]] = true
	}
	// Constants the Kotlin rows use instead of a literal ID.
	for _, m := range regexp.MustCompile(`NetworkSpec\((ArrivalsNetwork|PhoneNetwork)`).FindAllStringSubmatch(string(raw), -1) {
		specs[map[string]string{"ArrivalsNetwork": "quickshare", "PhoneNetwork": "androidcalllog"}[m[1]]] = true
	}
	want := append(IDs(), "gmail", "outlook", "imap", "pop3", "github", "bitchat", "localsend", "kdeconnect", "quickshare", "androidcalllog", "androidsms", "muxai")
	var missing []string
	for _, id := range want {
		if !specs[id] {
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("NetworkSpecs.kt has no row for %v; add one (networks.md \"Adding a network\")", missing)
	}
}

func TestBroadcastRefusal(t *testing.T) {
	for _, id := range []string{"discord", "x", "irc", "line", "googlechat", "bonjour", "bitchat", "localsend", "kdeconnect", "imap", "pop3", "androidsms"} {
		if BroadcastRefusal(id) == "" {
			t.Errorf("%s must refuse broadcasts (outbound.md \"Ban safety\")", id)
		}
	}
	if BroadcastRefusal("whatsapp") != "" || BroadcastRefusal("gmail") != "" {
		t.Error("WhatsApp and email take broadcasts")
	}
}

// The app offers Message on <network> for an email (Connect.kt emailChatNetworks) exactly where the
// core starts a chat by email (start_by_email), and only Google Chat's connector does.
func TestAppEmailNetworksFollowTheCore(t *testing.T) {
	var core []string
	for _, id := range IDs() {
		if StartsByEmail(id) {
			core = append(core, id)
		}
	}
	sort.Strings(core)
	if len(core) != 1 || core[0] != "googlechat" {
		t.Errorf("start_by_email is Yes for %v; only Google Chat's connector opens a DM from an email", core)
	}
	if StartsByEmail("gmail") || StartsByEmail("nope") {
		t.Error("only bridge networks start chats by email")
	}
	raw, err := os.ReadFile("../../app/shared/src/commonMain/kotlin/io/most/shared/Connect.kt")
	if err != nil {
		t.Skipf("no app sources beside the core: %v", err)
	}
	m := regexp.MustCompile(`val emailChatNetworks = listOf\(([^)]*)\)`).FindStringSubmatch(string(raw))
	if m == nil {
		t.Fatal("Connect.kt has no emailChatNetworks list")
	}
	var app []string
	for _, q := range regexp.MustCompile(`"([a-z]+)"`).FindAllStringSubmatch(m[1], -1) {
		app = append(app, q[1])
	}
	sort.Strings(app)
	if strings.Join(app, ",") != strings.Join(core, ",") {
		t.Errorf("Connect.kt emailChatNetworks = %v, core start_by_email = %v", app, core)
	}
}

// The app's liveLocation column says Yes exactly where the core follows live locations
// (live_location_receive), so the card never promises updates most does not receive.
func TestAppLiveLocationFollowsTheCore(t *testing.T) {
	raw, err := os.ReadFile("../../app/shared/src/commonMain/kotlin/io/most/shared/NetworkSpecs.kt")
	if err != nil {
		t.Skipf("no app sources beside the core: %v", err)
	}
	rows := regexp.MustCompile(`NetworkSpec\("([a-z0-9]+)"`).FindAllStringSubmatchIndex(string(raw), -1)
	for i, m := range rows {
		end := len(raw)
		if i+1 < len(rows) {
			end = rows[i+1][0]
		}
		id, row := string(raw[m[2]:m[3]]), string(raw[m[0]:end])
		n, ok := registry[id]
		if !ok {
			continue
		}
		app := regexp.MustCompile(`liveLocation = Feature\.Yes`).MatchString(row)
		if app != n.Caps.LiveLocationReceive.Supported {
			t.Errorf("%s: NetworkSpecs liveLocation Yes = %v, core live_location_receive = %v", id, app, n.Caps.LiveLocationReceive.Supported)
		}
	}
}

// checkPresence: every row declares how presence arrives and whether mux broadcasts its own
// (networks.md "Adding a network"). Only a network that needs our broadcast to receive presence
// may broadcast, and only networks with an OwnPresence call do.
// gatedPresenceSenders are the networks whose own presence goes through presence.MayBroadcast:
// WhatsApp through OwnPresence, XMPP through Settings.MayBroadcast (TestXMPPAsksTheGate).
var gatedPresenceSenders = map[string]bool{"whatsapp": true, "xmpp": true}

func checkPresence(t *testing.T, id string, c Capabilities) {
	t.Helper()
	switch c.PresenceReceive.Mode {
	case PresenceModePassive, PresenceModeRequiresOwnBroadcast, PresenceModeNone:
	default:
		t.Errorf("%s declares no presence_receive mode", id)
	}
	if c.PresenceReceive.Reason == "" || c.PresenceBroadcast.Reason == "" {
		t.Errorf("%s: presence capabilities need a reason", id)
	}
	needs := c.PresenceReceive.Mode == PresenceModeRequiresOwnBroadcast
	if c.PresenceBroadcast.Supported != needs {
		t.Errorf("%s: presence_broadcast = %v, but presence_receive = %s", id, c.PresenceBroadcast.Supported, c.PresenceReceive.Mode)
	}
	if c.PresenceBroadcast.Supported && !gatedPresenceSenders[id] {
		t.Errorf("%s broadcasts presence without an OwnPresence call gated by presence.MayBroadcast", id)
	}
}

// The app's presence column agrees with the core's presence_receive and presence_broadcast.
func TestAppPresenceFollowsTheCore(t *testing.T) {
	raw, err := os.ReadFile("../../app/shared/src/commonMain/kotlin/io/most/shared/NetworkSpecs.kt")
	if err != nil {
		t.Skipf("no app sources beside the core: %v", err)
	}
	rows := regexp.MustCompile(`NetworkSpec\("([a-z0-9]+)"`).FindAllStringSubmatchIndex(string(raw), -1)
	mode := regexp.MustCompile(`presence = (?:Presence\.(Passive|RequiresOwnBroadcast|No)\(|(NoPresence)\b)`)
	for i, m := range rows {
		end := len(raw)
		if i+1 < len(rows) {
			end = rows[i+1][0]
		}
		id, row := string(raw[m[2]:m[3]]), string(raw[m[0]:end])
		caps, ok := Capabilities{}, false
		if n, isNet := registry[id]; isNet {
			caps, ok = n.Caps, true
		} else if c, isSource := sourceCapabilities[id]; isSource {
			caps, ok = c, true
		}
		if !ok {
			continue
		}
		got := mode.FindStringSubmatch(row)
		if got == nil {
			t.Errorf("%s: NetworkSpecs has no presence", id)
			continue
		}
		want := map[PresenceMode]string{PresenceModePassive: "Passive", PresenceModeRequiresOwnBroadcast: "RequiresOwnBroadcast", PresenceModeNone: "No"}[caps.PresenceReceive.Mode]
		app := got[1]
		if got[2] != "" {
			app = "No"
		}
		if app != want {
			t.Errorf("%s: NetworkSpecs presence = %s, core presence_receive = %s", id, app, caps.PresenceReceive.Mode)
		}
	}
}

// The app's chatCustomization column agrees with the core's chat_customization.
func TestAppChatCustomizationFollowsTheCore(t *testing.T) {
	raw, err := os.ReadFile("../../app/shared/src/commonMain/kotlin/io/most/shared/NetworkSpecs.kt")
	if err != nil {
		t.Skipf("no app sources beside the core: %v", err)
	}
	rows := regexp.MustCompile(`NetworkSpec\("([a-z0-9]+)"`).FindAllStringSubmatchIndex(string(raw), -1)
	for i, m := range rows {
		end := len(raw)
		if i+1 < len(rows) {
			end = rows[i+1][0]
		}
		id, row := string(raw[m[2]:m[3]]), string(raw[m[0]:end])
		n, ok := registry[id]
		if !ok {
			continue
		}
		app := regexp.MustCompile(`chatCustomization = Feature\.Yes`).MatchString(row)
		if app != n.Caps.ChatCustomization.Supported {
			t.Errorf("%s: NetworkSpecs chatCustomization Yes = %v, core chat_customization = %v", id, app, n.Caps.ChatCustomization.Supported)
		}
	}
}

func TestHexColorReadsLightSpeedColours(t *testing.T) {
	for v, want := range map[int64]string{0: "", 0xFF0084FF: "#0084FF", 0x0084FF: "#0084FF", -16743169: "#0084FF", 0x00FFFFFF + 1: "#000000"} {
		if got := HexColor(v); got != want {
			t.Errorf("HexColor(%#x) = %q, want %q", v, got, want)
		}
	}
}

// The app's incomingCalls column agrees with the core's incoming_calls: the account's Incoming
// calls switch is offered exactly where a ringing call can reach mux (networks.md).
func TestAppIncomingCallsFollowTheCore(t *testing.T) {
	raw, err := os.ReadFile("../../app/shared/src/commonMain/kotlin/io/most/shared/NetworkSpecs.kt")
	if err != nil {
		t.Skipf("no app sources beside the core: %v", err)
	}
	rows := regexp.MustCompile(`NetworkSpec\("([a-z0-9]+)"`).FindAllStringSubmatchIndex(string(raw), -1)
	yes := regexp.MustCompile(`incomingCalls = Feature\.Yes`)
	seen := 0
	for i, m := range rows {
		end := len(raw)
		if i+1 < len(rows) {
			end = rows[i+1][0]
		}
		id, row := string(raw[m[2]:m[3]]), string(raw[m[0]:end])
		var caps Capabilities
		if n, isNet := registry[id]; isNet {
			caps = n.Caps
		} else if c, isSource := sourceCapabilities[id]; isSource {
			caps = c
		} else if c, known := declared[id]; known {
			// A network not built into this binary (Matrix needs the goolm tag): check its row.
			caps = c
		} else {
			if yes.MatchString(row) {
				t.Errorf("%s: NetworkSpecs says incoming calls ring, but the core declares no capabilities for it", id)
			}
			continue
		}
		seen++
		if app := yes.MatchString(row); app != caps.IncomingCalls.Supported {
			t.Errorf("%s: NetworkSpecs incomingCalls Yes = %v, core incoming_calls = %v", id, app, caps.IncomingCalls.Supported)
		}
	}
	if seen == 0 {
		t.Fatal("no NetworkSpecs rows matched a core network")
	}
}
