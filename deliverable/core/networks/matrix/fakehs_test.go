//go:build goolm

package matrix

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeHS is a small in-memory Matrix homeserver for tests: logins, rooms, sync with to-device
// messages, device and cross-signing keys, one-time keys, account data, key backup and media. It
// stores what clients upload and hands it back, so real mautrix-go crypto runs against it.
type fakeHS struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	passwords map[string]string                    // user -> password
	tokens    map[string][2]string                 // access token -> user, device
	devices   map[string]map[string]map[string]any // user -> device -> device keys
	otks      map[string]map[string]map[string]any // user -> device -> key ID -> key
	fallback  map[string]map[string]map[string]any
	xsign     map[string]map[string]map[string]any  // user -> master/self_signing/user_signing -> key
	toDevice  map[string][]map[string]any           // user|device -> events
	account   map[string]map[string]json.RawMessage // user -> type -> content
	rooms     map[string]*fakeRoom
	log       []logEntry
	media     map[string][]byte
	backupVer map[string]any
	backup    map[string]map[string]any // room -> session -> data
	sent      []map[string]any          // events clients sent, in order
	writes    []string                  // the method and path of every authenticated non-GET request
	readMarks []map[string]any
	created   []map[string]any // createRoom bodies, in order
	nextID    int

	// thirdParty links emails and phone numbers to users (medium|address -> user); noThirdParty
	// makes the server refuse third-party identifiers, as a server without email login does.
	thirdParty   map[string]string
	noThirdParty bool
	identifiers  []map[string]any // the identifiers of password logins, in order
}

type fakeRoom struct {
	id    string
	state map[string]map[string]any // type|state_key -> event
}

type logEntry struct {
	room  string
	event map[string]any
}

const fakeServer = "fake.test"

func newFakeHS(t *testing.T) *fakeHS {
	f := &fakeHS{
		t: t, passwords: map[string]string{}, tokens: map[string][2]string{},
		devices: map[string]map[string]map[string]any{}, otks: map[string]map[string]map[string]any{},
		fallback: map[string]map[string]map[string]any{}, xsign: map[string]map[string]map[string]any{},
		toDevice: map[string][]map[string]any{}, account: map[string]map[string]json.RawMessage{},
		rooms: map[string]*fakeRoom{}, media: map[string][]byte{}, backup: map[string]map[string]any{},
		thirdParty: map[string]string{},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeHS) locked(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeHS) id() string {
	f.nextID++
	return strconv.Itoa(f.nextID)
}

// addRoom creates a room with its state events; members join.
func (f *fakeHS) addRoom(roomID string, members []string, extra ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := &fakeRoom{id: roomID, state: map[string]map[string]any{}}
	f.rooms[roomID] = r
	put := func(evt map[string]any) {
		evt["event_id"] = "$s" + f.id()
		evt["origin_server_ts"] = time.Now().UnixMilli()
		evt["room_id"] = roomID
		r.state[evt["type"].(string)+"|"+evt["state_key"].(string)] = evt
	}
	put(map[string]any{"type": "m.room.create", "state_key": "", "sender": members[0], "content": map[string]any{"room_version": "10"}})
	for _, m := range members {
		put(map[string]any{"type": "m.room.member", "state_key": m, "sender": m, "content": map[string]any{"membership": "join", "displayname": strings.TrimPrefix(strings.Split(m, ":")[0], "@")}})
	}
	for _, e := range extra {
		put(e)
	}
}

func (f *fakeHS) isMember(room *fakeRoom, user string) bool {
	m := room.state["m.room.member|"+user]
	if m == nil {
		return false
	}
	c, _ := m["content"].(map[string]any)
	return c["membership"] == "join"
}

func (f *fakeHS) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeHS) errorJSON(w http.ResponseWriter, status int, code, msg string) {
	f.writeJSON(w, status, map[string]any{"errcode": code, "error": msg})
}

func decode(r *http.Request) map[string]any {
	var body map[string]any
	data, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(data, &body)
	return body
}

func (f *fakeHS) serve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.EscapedPath()
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case p == "/_matrix/client/versions":
		f.writeJSON(w, 200, map[string]any{"versions": []string{"v1.11"}})
		return
	case p == "/_matrix/client/v3/login" && r.Method == http.MethodGet:
		f.writeJSON(w, 200, map[string]any{"flows": []any{map[string]any{"type": "m.login.password"}, map[string]any{"type": "m.login.sso"}, map[string]any{"type": "m.login.token"}}})
		return
	case p == "/_matrix/client/v3/login":
		f.login(w, decode(r))
		return
	}
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	who, ok := f.tokens[auth]
	if !ok {
		f.errorJSON(w, 401, "M_UNKNOWN_TOKEN", "unknown token")
		return
	}
	user, device := who[0], who[1]
	if r.Method != http.MethodGet {
		f.writes = append(f.writes, r.Method+" "+p)
	}
	segs := strings.Split(strings.TrimPrefix(p, "/_matrix/"), "/")
	for i := range segs {
		segs[i], _ = url.PathUnescape(segs[i])
	}
	switch {
	case p == "/_matrix/client/v3/sync":
		f.sync(w, r, user, device)
	case p == "/_matrix/client/v3/createRoom" && r.Method == http.MethodPost:
		body := decode(r)
		f.created = append(f.created, body)
		roomID := "!created" + f.id() + ":" + fakeServer
		f.mu.Unlock()
		f.addRoom(roomID, []string{user})
		f.mu.Lock()
		f.writeJSON(w, 200, map[string]any{"room_id": roomID})
	case strings.HasPrefix(p, "/_matrix/client/v3/profile/"):
		f.writeJSON(w, 200, map[string]any{"displayname": strings.TrimPrefix(strings.Split(segs[3], ":")[0], "@")})
	case p == "/_matrix/client/v3/keys/upload":
		f.keysUpload(w, decode(r), user, device)
	case p == "/_matrix/client/v3/keys/query":
		f.keysQuery(w, decode(r))
	case p == "/_matrix/client/v3/keys/claim":
		f.keysClaim(w, decode(r))
	case p == "/_matrix/client/v3/keys/device_signing/upload":
		body := decode(r)
		if f.xsign[user] == nil {
			f.xsign[user] = map[string]map[string]any{}
		}
		for _, k := range []string{"master_key", "self_signing_key", "user_signing_key"} {
			if v, ok := body[k].(map[string]any); ok {
				f.xsign[user][k] = v
			}
		}
		f.writeJSON(w, 200, map[string]any{})
	case p == "/_matrix/client/v3/keys/signatures/upload":
		f.signaturesUpload(w, decode(r))
	case len(segs) >= 4 && segs[1] == "v3" && segs[2] == "sendToDevice":
		body := decode(r)
		msgs, _ := body["messages"].(map[string]any)
		for target, byDevice := range msgs {
			for dev, content := range byDevice.(map[string]any) {
				targets := []string{dev}
				if dev == "*" {
					targets = nil
					for d := range f.devices[target] {
						targets = append(targets, d)
					}
				}
				for _, d := range targets {
					k := target + "|" + d
					f.toDevice[k] = append(f.toDevice[k], map[string]any{"type": segs[3], "sender": user, "content": content})
				}
			}
		}
		f.writeJSON(w, 200, map[string]any{})
	case len(segs) >= 6 && segs[1] == "v3" && segs[2] == "user" && segs[4] == "account_data":
		typ := segs[5]
		if r.Method == http.MethodPut {
			data, _ := io.ReadAll(r.Body)
			if f.account[user] == nil {
				f.account[user] = map[string]json.RawMessage{}
			}
			f.account[user][typ] = data
			f.writeJSON(w, 200, map[string]any{})
			return
		}
		if data, ok := f.account[user][typ]; ok {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
			return
		}
		f.errorJSON(w, 404, "M_NOT_FOUND", "no account data")
	case len(segs) >= 5 && segs[1] == "v3" && segs[2] == "rooms":
		f.room(w, r, segs, user)
	case p == "/_matrix/client/v3/room_keys/version":
		if r.Method == http.MethodPost {
			body := decode(r)
			body["version"], body["count"], body["etag"] = "1", 0, "1"
			f.backupVer = body
			f.writeJSON(w, 200, map[string]any{"version": "1"})
			return
		}
		if f.backupVer == nil {
			f.errorJSON(w, 404, "M_NOT_FOUND", "no backup")
			return
		}
		f.writeJSON(w, 200, f.backupVer)
	case strings.HasPrefix(p, "/_matrix/client/v3/room_keys/keys"):
		f.roomKeys(w, r, segs)
	case p == "/_matrix/media/v3/upload" || p == "/_matrix/client/v1/media/upload":
		data, _ := io.ReadAll(r.Body)
		id := "m" + f.id()
		f.media[id] = data
		f.writeJSON(w, 200, map[string]any{"content_uri": "mxc://" + fakeServer + "/" + id})
	case len(segs) == 6 && segs[0] == "client" && segs[1] == "v1" && segs[2] == "media" && segs[3] == "download":
		data, ok := f.media[segs[5]]
		if !ok {
			f.errorJSON(w, 404, "M_NOT_FOUND", "no media")
			return
		}
		_, _ = w.Write(data)
	default:
		f.errorJSON(w, 404, "M_UNRECOGNIZED", p)
	}
}

func (f *fakeHS) login(w http.ResponseWriter, body map[string]any) {
	var user string
	switch body["type"] {
	case "m.login.password":
		ident, _ := body["identifier"].(map[string]any)
		f.identifiers = append(f.identifiers, ident)
		name, _ := ident["user"].(string)
		switch ident["type"] {
		case "m.id.user":
			if !strings.HasPrefix(name, "@") {
				name = "@" + name + ":" + fakeServer
			}
		case "m.id.thirdparty":
			if f.noThirdParty {
				f.errorJSON(w, 400, "M_UNRECOGNIZED", "Unsupported identifier type")
				return
			}
			medium, _ := ident["medium"].(string)
			address, _ := ident["address"].(string)
			name = f.thirdParty[medium+"|"+strings.ToLower(address)]
		default:
			f.errorJSON(w, 400, "M_UNKNOWN", "bad identifier")
			return
		}
		if pw, ok := f.passwords[name]; !ok || pw != body["password"] {
			f.errorJSON(w, 403, "M_FORBIDDEN", "Invalid username or password")
			return
		}
		user = name
	case "m.login.token":
		tok, _ := body["token"].(string)
		user, _ = strings.CutPrefix(tok, "logintoken-")
		if _, ok := f.passwords[user]; !ok {
			f.errorJSON(w, 403, "M_FORBIDDEN", "Invalid token")
			return
		}
	default:
		f.errorJSON(w, 400, "M_UNKNOWN", "bad type")
		return
	}
	device, _ := body["device_id"].(string)
	if device == "" {
		device = "DEV" + f.id()
	}
	token := "tok-" + f.id()
	f.tokens[token] = [2]string{user, device}
	f.writeJSON(w, 200, map[string]any{"user_id": user, "access_token": token, "device_id": device})
}

// addToken gives a test client a session without a login request.
func (f *fakeHS) addToken(user, device, password string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.passwords[user] = password
	token := "tok-" + user + "-" + device
	f.tokens[token] = [2]string{user, device}
	return token
}

func (f *fakeHS) sync(w http.ResponseWriter, r *http.Request, user, device string) {
	q := r.URL.Query()
	// Every sync must stay offline: a sync without set_presence marks the user online
	// (safety.md "Incognito and presence").
	if got := q.Get("set_presence"); got != "offline" {
		f.t.Errorf("sync announced presence: set_presence=%q", got)
	}
	since, _ := strconv.Atoi(q.Get("since"))
	initial := q.Get("since") == ""
	timeout, _ := strconv.Atoi(q.Get("timeout"))
	deadline := time.Now().Add(time.Duration(min(timeout, 200)) * time.Millisecond)
	key := user + "|" + device
	for !initial && len(f.log) <= since && len(f.toDevice[key]) == 0 && time.Now().Before(deadline) {
		f.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		f.mu.Lock()
	}
	join := map[string]any{}
	roomOf := func(id string) map[string]any {
		if join[id] == nil {
			join[id] = map[string]any{"timeline": map[string]any{"events": []any{}}, "state": map[string]any{"events": []any{}}, "ephemeral": map[string]any{"events": []any{}}}
		}
		return join[id].(map[string]any)
	}
	if initial {
		for id, room := range f.rooms {
			if !f.isMember(room, user) {
				continue
			}
			rm := roomOf(id)
			var state []any
			for _, evt := range room.state {
				state = append(state, evt)
			}
			rm["state"] = map[string]any{"events": state}
		}
	}
	for i, entry := range f.log {
		if !initial && i < since {
			continue
		}
		room := f.rooms[entry.room]
		if !f.isMember(room, user) {
			continue
		}
		tl := roomOf(entry.room)["timeline"].(map[string]any)
		tl["events"] = append(tl["events"].([]any), entry.event)
	}
	resp := map[string]any{
		"next_batch":                 strconv.Itoa(len(f.log)),
		"rooms":                      map[string]any{"join": join},
		"to_device":                  map[string]any{"events": f.toDevice[key]},
		"device_one_time_keys_count": map[string]any{"signed_curve25519": len(f.otks[user][device])},
	}
	delete(f.toDevice, key)
	if initial {
		var ad []any
		for typ, content := range f.account[user] {
			if typ == "m.direct" {
				ad = append(ad, map[string]any{"type": typ, "content": content})
			}
		}
		resp["account_data"] = map[string]any{"events": ad}
	}
	f.writeJSON(w, 200, resp)
}

func (f *fakeHS) keysUpload(w http.ResponseWriter, body map[string]any, user, device string) {
	if dk, ok := body["device_keys"].(map[string]any); ok {
		if f.devices[user] == nil {
			f.devices[user] = map[string]map[string]any{}
		}
		f.devices[user][device] = dk
	}
	store := func(m map[string]map[string]map[string]any, keys map[string]any) {
		if m[user] == nil {
			m[user] = map[string]map[string]any{}
		}
		if m[user][device] == nil {
			m[user][device] = map[string]any{}
		}
		for k, v := range keys {
			m[user][device][k] = v
		}
	}
	if otk, ok := body["one_time_keys"].(map[string]any); ok {
		store(f.otks, otk)
	}
	if fb, ok := body["fallback_keys"].(map[string]any); ok {
		store(f.fallback, fb)
	}
	f.writeJSON(w, 200, map[string]any{"one_time_key_counts": map[string]any{"signed_curve25519": len(f.otks[user][device])}})
}

func (f *fakeHS) keysQuery(w http.ResponseWriter, body map[string]any) {
	want, _ := body["device_keys"].(map[string]any)
	dk, master, self, usk := map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}
	for user, devs := range want {
		list, _ := devs.([]any)
		out := map[string]any{}
		for dev, keys := range f.devices[user] {
			if len(list) == 0 || contains(list, dev) {
				out[dev] = keys
			}
		}
		dk[user] = out
		if x := f.xsign[user]; x != nil {
			if x["master_key"] != nil {
				master[user] = x["master_key"]
			}
			if x["self_signing_key"] != nil {
				self[user] = x["self_signing_key"]
			}
			if x["user_signing_key"] != nil {
				usk[user] = x["user_signing_key"]
			}
		}
	}
	f.writeJSON(w, 200, map[string]any{"device_keys": dk, "master_keys": master, "self_signing_keys": self, "user_signing_keys": usk, "failures": map[string]any{}})
}

func contains(list []any, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func (f *fakeHS) keysClaim(w http.ResponseWriter, body map[string]any) {
	want, _ := body["one_time_keys"].(map[string]any)
	out := map[string]any{}
	for user, devs := range want {
		byDev := map[string]any{}
		for dev := range devs.(map[string]any) {
			for k, v := range f.otks[user][dev] {
				byDev[dev] = map[string]any{k: v}
				delete(f.otks[user][dev], k)
				break
			}
			if byDev[dev] == nil {
				for k, v := range f.fallback[user][dev] {
					byDev[dev] = map[string]any{k: v}
					break
				}
			}
		}
		out[user] = byDev
	}
	f.writeJSON(w, 200, map[string]any{"one_time_keys": out, "failures": map[string]any{}})
}

// signaturesUpload merges uploaded signatures into the stored device or cross-signing keys.
func (f *fakeHS) signaturesUpload(w http.ResponseWriter, body map[string]any) {
	merge := func(target map[string]any, signed map[string]any) {
		sigs, _ := signed["signatures"].(map[string]any)
		have, _ := target["signatures"].(map[string]any)
		if have == nil {
			have = map[string]any{}
			target["signatures"] = have
		}
		for signer, byKey := range sigs {
			h, _ := have[signer].(map[string]any)
			if h == nil {
				h = map[string]any{}
				have[signer] = h
			}
			for k, v := range byKey.(map[string]any) {
				h[k] = v
			}
		}
	}
	for user, byKey := range body {
		for keyID, signed := range byKey.(map[string]any) {
			if dev := f.devices[user][keyID]; dev != nil {
				merge(dev, signed.(map[string]any))
				continue
			}
			for _, k := range f.xsign[user] {
				keys, _ := k["keys"].(map[string]any)
				if _, ok := keys["ed25519:"+keyID]; ok {
					merge(k, signed.(map[string]any))
				}
			}
		}
	}
	f.writeJSON(w, 200, map[string]any{"failures": map[string]any{}})
}

func (f *fakeHS) room(w http.ResponseWriter, r *http.Request, segs []string, user string) {
	room := f.rooms[segs[3]]
	if room == nil {
		f.errorJSON(w, 404, "M_NOT_FOUND", "no room")
		return
	}
	switch segs[4] {
	case "send", "redact":
		body := decode(r)
		evt := map[string]any{"type": segs[5], "sender": user, "content": body, "event_id": "$e" + f.id(), "origin_server_ts": time.Now().UnixMilli(), "room_id": room.id}
		if segs[4] == "redact" {
			evt["type"], evt["redacts"] = "m.room.redaction", segs[5]
		}
		f.log = append(f.log, logEntry{room.id, evt})
		f.sent = append(f.sent, evt)
		f.writeJSON(w, 200, map[string]any{"event_id": evt["event_id"]})
	case "state":
		if r.Method == http.MethodPut && len(segs) >= 6 {
			// PUT rooms/{room}/state/{type}/{state_key}
			stateKey := ""
			if len(segs) >= 7 {
				stateKey, _ = url.PathUnescape(segs[6])
			}
			evt := map[string]any{"type": segs[5], "state_key": stateKey, "sender": user, "content": decode(r),
				"event_id": "$e" + f.id(), "origin_server_ts": time.Now().UnixMilli(), "room_id": room.id}
			room.state[segs[5]+"|"+stateKey] = evt
			f.log = append(f.log, logEntry{room.id, evt})
			f.sent = append(f.sent, evt)
			f.writeJSON(w, 200, map[string]any{"event_id": evt["event_id"]})
			return
		}
		var out []any
		for _, evt := range room.state {
			out = append(out, evt)
		}
		f.writeJSON(w, 200, out)
	case "members":
		var out []any
		for k, evt := range room.state {
			if strings.HasPrefix(k, "m.room.member|") {
				out = append(out, evt)
			}
		}
		f.writeJSON(w, 200, map[string]any{"chunk": out})
	case "messages":
		f.writeJSON(w, 200, map[string]any{"chunk": []any{}, "start": "s", "end": ""})
	case "event":
		want, _ := url.PathUnescape(segs[5])
		for _, entry := range f.log {
			if entry.room == room.id && entry.event["event_id"] == want {
				f.writeJSON(w, 200, entry.event)
				return
			}
		}
		f.errorJSON(w, 404, "M_NOT_FOUND", "no event")
	case "read_markers":
		f.readMarks = append(f.readMarks, decode(r))
		f.writeJSON(w, 200, map[string]any{})
	default:
		f.writeJSON(w, 200, map[string]any{})
	}
}

func (f *fakeHS) roomKeys(w http.ResponseWriter, r *http.Request, segs []string) {
	// segs: client v3 room_keys keys [room [session]]
	if r.Method == http.MethodPut && len(segs) == 6 {
		if f.backup[segs[4]] == nil {
			f.backup[segs[4]] = map[string]any{}
		}
		f.backup[segs[4]][segs[5]] = decode(r)
		f.writeJSON(w, 200, map[string]any{"count": 1, "etag": "2"})
		return
	}
	if r.Method == http.MethodPut {
		body := decode(r)
		rooms, _ := body["rooms"].(map[string]any)
		for room, v := range rooms {
			sessions, _ := v.(map[string]any)["sessions"].(map[string]any)
			if f.backup[room] == nil {
				f.backup[room] = map[string]any{}
			}
			for s, data := range sessions {
				f.backup[room][s] = data
			}
		}
		f.writeJSON(w, 200, map[string]any{"count": len(f.backup), "etag": "2"})
		return
	}
	if len(segs) == 6 {
		data, ok := f.backup[segs[4]][segs[5]]
		if !ok {
			f.errorJSON(w, 404, "M_NOT_FOUND", "no key")
			return
		}
		f.writeJSON(w, 200, data)
		return
	}
	rooms := map[string]any{}
	for room, sessions := range f.backup {
		rooms[room] = map[string]any{"sessions": sessions}
	}
	f.writeJSON(w, 200, map[string]any{"rooms": rooms})
}

// sentOfType returns the events clients sent of one type.
func (f *fakeHS) sentOfType(typ string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, e := range f.sent {
		if e["type"] == typ {
			out = append(out, e)
		}
	}
	return out
}

func (f *fakeHS) String() string { return fmt.Sprintf("fakeHS(%s)", f.srv.URL) }
