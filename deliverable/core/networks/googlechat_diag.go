//go:build !no_googlechat

package networks

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	gchat "github.com/Deniel9204/mautrix-googlechat/pkg/connector"
	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
)

// The Google Chat login's checks and diagnosis (chat-networks.md "Google Chat", Login): a phone user
// agent is replaced with the desktop one before the connector sees it, and a refused check is
// followed by one diagnostic request whose shape, never its cookies or any email, is logged and
// turned into a one-sentence cause for the step's error.

// googleChatCookieLogin wraps the connector's cookie login.
type googleChatCookieLogin struct {
	inner bridgev2.LoginProcessCookies
	// desktopAgent replaces a phone or webview user agent with the desktop one: set for the
	// browser flow, whose cookies come from chat.google.com loaded as a desktop site.
	desktopAgent bool
	// diagnose runs the diagnostic request; nil uses Google's /mole/world.
	diagnose func(ctx context.Context, cookies map[string]string, userAgent string) GoogleChatDiagnosis
}

var _ bridgev2.LoginProcessCookies = (*googleChatCookieLogin)(nil)

func (l *googleChatCookieLogin) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	return l.inner.Start(ctx)
}

func (l *googleChatCookieLogin) Cancel() { l.inner.Cancel() }

func (l *googleChatCookieLogin) SubmitCookies(ctx context.Context, cookies map[string]string) (*bridgev2.LoginStep, error) {
	log := zerolog.Ctx(ctx)
	ua := strings.TrimSpace(cookies[googleChatUserAgentField])
	kind := UserAgentKind(ua)
	replaced := false
	if l.desktopAgent && (kind == "mobile" || kind == "webview") {
		cookies = cloneMap(cookies)
		cookies[googleChatUserAgentField] = GoogleChatDesktop.UserAgent
		ua = GoogleChatDesktop.UserAgent
		replaced = true
	}
	log.Info().Strs("cookie_names", cookieNames(cookies)).Str("user_agent_kind", kind).Bool("user_agent_replaced", replaced).
		Msg("Google Chat cookies submitted")
	step, err := l.inner.SubmitCookies(ctx, cookies)
	if err == nil || !(errors.Is(err, gchat.ErrLoginFailed) || errors.Is(err, gchat.ErrLoginCookiesInvalid)) {
		return step, err
	}
	diagnose := l.diagnose
	if diagnose == nil {
		diagnose = func(ctx context.Context, cookies map[string]string, ua string) GoogleChatDiagnosis {
			return DiagnoseGoogleChat(ctx, &http.Client{Timeout: 20 * time.Second}, googleChatMoleWorldBase, cookies, ua, googleHost)
		}
	}
	d := diagnose(ctx, cookies, ua)
	d.Log(log.Warn()).Str("user_agent_kind", kind).Bool("user_agent_replaced", replaced).
		Msg("Google Chat login check failed: diagnosis of /mole/world")
	return nil, bridgev2.WrapRespErrManual(errors.New(d.Reason()), "IO.MOST.GOOGLECHAT.REFUSED", 400)
}

func cloneMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// cookieNames lists the submitted cookies by name, never value, without the user agent field.
func cookieNames(cookies map[string]string) []string {
	out := make([]string, 0, len(cookies))
	for k, v := range cookies {
		if k != googleChatUserAgentField && v != "" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// UserAgentKind classifies a user agent without logging it: "none", "webview" (Android's webview,
// "; wv)"), "mobile" or "desktop".
func UserAgentKind(ua string) string {
	switch {
	case strings.TrimSpace(ua) == "":
		return "none"
	case strings.Contains(ua, "; wv)"):
		return "webview"
	case strings.Contains(ua, "Mobile"), strings.Contains(ua, "Android"), strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"):
		return "mobile"
	default:
		return "desktop"
	}
}

// googleChatMoleWorldBase is the connector's fixed account-0 base for /mole/world.
const googleChatMoleWorldBase = "https://chat.google.com/u/0"

// googleChatMoleWorldHS is the connector's own "hs" parameter of its /mole/world request, so the
// diagnostic request is the same one.
const googleChatMoleWorldHS = `["h_hs",null,null,[1,0],null,null,"gmail.pinto-server_20230730.06_p0",1,null,[15,38,36,35,26,30,41,18,24,11,21,14,6],null,null,"3Mu86PSulM4.en..es5",0,null,null,[0]]`

// googleHost is where the connector sends its cookies: google.com and its subdomains.
func googleHost(host string) bool {
	return host == "google.com" || strings.HasSuffix(host, ".google.com")
}

// GoogleChatDiagnosis is the shape of a /mole/world answer: nothing in it is a cookie value or an
// email address.
type GoogleChatDiagnosis struct {
	// Err is a transport failure, when the request got no answer.
	Err        string
	Status     int
	Hops       []string // each redirect's host and path
	FinalHost  string
	FinalPath  string
	Title      string // emails masked, at most 80 characters
	UIName     string // WIZ_global_data's qwAQke, such as AccountsSignInUi
	Markers    []string
	BodyLength int
}

// Has reports whether the page held the named marker.
func (d GoogleChatDiagnosis) Has(marker string) bool {
	for _, m := range d.Markers {
		if m == marker {
			return true
		}
	}
	return false
}

// Log adds the diagnosis to a log event.
func (d GoogleChatDiagnosis) Log(e *zerolog.Event) *zerolog.Event {
	if d.Err != "" {
		e = e.Str("request_error", d.Err)
	}
	return e.Int("status", d.Status).Strs("redirects", d.Hops).Str("final_host", d.FinalHost).Str("final_path", d.FinalPath).
		Str("title", d.Title).Str("ui_name", d.UIName).Strs("markers", d.Markers).Int("body_length", d.BodyLength).
		Str("cause", d.Reason())
}

// googleChatMarkers are what a /mole/world answer is checked for, by name.
var googleChatMarkers = []struct {
	name string
	re   *regexp.Regexp
}{
	{"wiz_global_data", regexp.MustCompile(`WIZ_global_data`)},
	// The form the connector reads; WIZ_global_data in another form means Google changed the page.
	{"wiz_connector_form", regexp.MustCompile(`>window.WIZ_global_data = ({.+?});</script>`)},
	{"xsrf_token", regexp.MustCompile(`"SMqcke":"`)},
	{"accounts_sign_in_ui", regexp.MustCompile(`AccountsSignInUi`)},
	{"sign_in_form", regexp.MustCompile(`(?i)accounts\.google\.com/(ServiceLogin|v3/signin|signin/)|identifierId`)},
	{"consent", regexp.MustCompile(`(?i)consent\.google\.com|before you continue to google`)},
	{"app_page", regexp.MustCompile(GoogleChatDesktop.AppPagePattern)},
	{"chat_unavailable", regexp.MustCompile(`(?i)chat (isn't|is not|is currently not) (available|enabled|turned on)|turn on (google )?chat|chat is off|not available for your (account|organi[sz]ation)`)},
	{"unsupported_browser", regexp.MustCompile(`(?i)(browser|version) (isn't|is not|is no longer) supported|unsupported browser|upgrade your browser`)},
	{"unusual_traffic", regexp.MustCompile(`(?i)unusual traffic|/sorry/index|recaptcha`)},
}

var (
	titleRe  = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	uiNameRe = regexp.MustCompile(`"qwAQke":"([A-Za-z0-9_]+)"`)
	emailRe  = regexp.MustCompile(`[\w.+%-]+@[\w-]+(\.[\w-]+)+`)
	spaceRe  = regexp.MustCompile(`\s+`)
)

// DiagnoseGoogleChat sends the connector's /mole/world request again, with the same cookies as
// the connector's jar sends them (names upper-cased, only to hosts allowed by sendCookies) and the
// same user agent, and describes the answer.
func DiagnoseGoogleChat(ctx context.Context, client *http.Client, base string, cookies map[string]string, ua string, sendCookies func(host string) bool) GoogleChatDiagnosis {
	var d GoogleChatDiagnosis
	if ua == "" {
		ua = GoogleChatDesktop.UserAgent
	}
	header := googleChatCookieHeader(cookies)
	qs := url.Values{
		"origin": {"https://mail.google.com"},
		"shell":  {"9"},
		"hl":     {"en"},
		"wfi":    {"gtn-roster-iframe-id"},
		"hs":     {googleChatMoleWorldHS},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/mole/world?"+qs.Encode(), nil)
	if err != nil {
		d.Err = err.Error()
		return d
	}
	setCookies := func(r *http.Request) {
		if sendCookies(r.URL.Hostname()) && header != "" {
			r.Header.Set("Cookie", header)
		} else {
			r.Header.Del("Cookie")
		}
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("refer", "https://mail.google.com/")
	setCookies(req)
	c := *client
	c.Jar = nil
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return http.ErrUseLastResponse
		}
		d.Hops = append(d.Hops, r.URL.Host+r.URL.Path)
		setCookies(r)
		return nil
	}
	resp, err := c.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err // the URL carries the query, which is not logged
		}
		d.Err = err.Error()
		return d
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	d.Status = resp.StatusCode
	d.FinalHost = resp.Request.URL.Host
	d.FinalPath = resp.Request.URL.Path
	d.BodyLength = len(body)
	describeGoogleChatPage(&d, body)
	return d
}

// describeGoogleChatPage fills in the title, UI name and markers of a page.
func describeGoogleChatPage(d *GoogleChatDiagnosis, body []byte) {
	if m := titleRe.FindSubmatch(body); m != nil {
		t := spaceRe.ReplaceAllString(strings.TrimSpace(html.UnescapeString(string(m[1]))), " ")
		t = emailRe.ReplaceAllString(t, "<email>")
		if r := []rune(t); len(r) > 80 {
			t = string(r[:80])
		}
		d.Title = t
	}
	if m := uiNameRe.FindSubmatch(body); m != nil {
		d.UIName = string(m[1])
	}
	for _, mk := range googleChatMarkers {
		if mk.re.Match(body) {
			d.Markers = append(d.Markers, mk.name)
		}
	}
}

// googleChatCookieHeader builds the Cookie header the way the connector's jar does: upper-cased
// names, sorted, values unquoted.
func googleChatCookieHeader(cookies map[string]string) string {
	jar := map[string]string{}
	for k, v := range cookies {
		if k == googleChatUserAgentField || v == "" {
			continue
		}
		jar[strings.ToUpper(k)] = v
	}
	names := make([]string, 0, len(jar))
	for k := range jar {
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, k := range names {
		parts[i] = k + "=" + jar[k]
	}
	return strings.Join(parts, "; ")
}

// Reason is the diagnosis as one sentence for the login step's error.
func (d GoogleChatDiagnosis) Reason() string {
	switch {
	case d.Err != "":
		return "mux couldn't reach Google to check the sign-in. Check the connection and try again."
	case d.Has("unusual_traffic"):
		return "Google flagged the request as unusual traffic."
	case d.FinalHost == "consent.google.com" || d.Has("consent"):
		return "Google wants its consent page answered first. Open chat.google.com in a browser once, then try again."
	case d.UIName == "AccountsSignInUi" || d.FinalHost == "accounts.google.com" || (d.Has("sign_in_form") && !d.Has("xsrf_token")):
		return "Google asked to sign in again, so it didn't take this session."
	case d.Has("app_page") && !d.Has("xsrf_token"):
		return "Google sent its app download page instead of Chat, as it does for phones."
	case d.Has("chat_unavailable"):
		return "Google Chat isn't turned on for this Google account."
	case d.Has("unsupported_browser"):
		return "Google said this browser isn't supported."
	case d.Status != http.StatusOK:
		return fmt.Sprintf("Google answered with an error (HTTP %d).", d.Status)
	case d.Has("wiz_connector_form") && d.Has("xsrf_token"):
		return "Chat's page looked right on a second check, so a later step failed. Try again; the log has details."
	case d.Has("wiz_global_data"):
		return "Chat's page has changed, so its data can't be read."
	default:
		return "Chat's page didn't have the data mux needs. The log has details."
	}
}
