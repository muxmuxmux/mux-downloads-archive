package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"most/core/feedback"
	"most/core/muxai"
	"most/core/sources/gmail"
	"most/core/store"
	tb "most/core/toolbroker"
)

// feedbackReportTTL bounds how long a built report waits for the user's tap. It outlives the
// 10-minute approval, so the report the card describes is the one an approval sends.
const feedbackReportTTL = 15 * time.Minute

// feedbackReportsMax bounds the reports held in memory at once.
const feedbackReportsMax = 8

// feedbackLogLines is how many of the newest core log lines a report holds, as in the app.
const feedbackLogLines = 2000

// feedbackReport is one built report, held in memory between the card and the tap.
type feedbackReport struct {
	built    time.Time
	zip      []byte
	zipName  string
	digest   string
	body     string
	included []string
	files    []feedbackFileInfo
	logLines int
	logFrom  string
	logTo    string
}

type feedbackFileInfo struct {
	Name string `json:"name"`
	Size int    `json:"size"`
}

// feedbackArgs are mux.send_feedback's arguments after defaults.
type feedbackArgs struct {
	message   string
	accountID string
	subject   string
	choices   feedback.Choices
	// screenshot is whether the user asked for one; Core never has one.
	screenshot bool
}

// feedbackCard is the card's exact content: what is attached, from where, to where.
type feedbackCard struct {
	Action        string             `json:"action"`
	AccountID     string             `json:"account_id"`
	From          string             `json:"from"`
	To            string             `json:"to"`
	Subject       string             `json:"subject"`
	Message       string             `json:"message"`
	Included      []string           `json:"included"`
	Unavailable   []string           `json:"unavailable,omitempty"`
	PersonalData  string             `json:"personal_data"`
	LogLines      int                `json:"log_lines,omitempty"`
	LogFrom       string             `json:"log_from,omitempty"`
	LogTo         string             `json:"log_to,omitempty"`
	Files         []feedbackFileInfo `json:"files"`
	Attachment    string             `json:"attachment"`
	AttachmentLen int                `json:"attachment_size"`
	SizeLabel     string             `json:"attachment_size_label"`
	ReportSHA256  string             `json:"report_sha256"`
}

// mcpSendFeedback sends the report through the account's normal email path; tests replace it.
func (c *Core) mcpSendFeedback(ctx context.Context, accountID, subject string, rep *feedbackReport) (*store.Item, error) {
	c.mcp.mu.Lock()
	f := c.mcp.sendFeedback
	c.mcp.mu.Unlock()
	if f != nil {
		return f(ctx, accountID, subject, rep)
	}
	acc := c.gmailByID(accountID)
	if acc == nil {
		return nil, errors.New("the account is not connected")
	}
	att := &store.PersonMultiSendAttachment{Kind: "file", Mime: "application/zip", Name: rep.zipName, Size: int64(len(rep.zip))}
	return acc.SendNewWithAttachment(ctx, []gmail.Address{{Addr: feedback.Address}}, subject, rep.body, att, rep.zip)
}

func (c *Core) registerMuxFeedbackTool(b *tb.Broker) {
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.send_feedback", Group: tb.GroupSend, Title: "Send feedback",
		Description: "Sends the user's feedback or bug report to the mux developers (" + feedback.Address + ") as a redacted " +
			"report ZIP, from one of the user's email accounts that can send. Pass from_account only as the user chose it; if it " +
			"is missing or cannot send, the call fails and lists the accounts that can send, so ask the user which one. " +
			"Send follows the user's approval settings. Report only the outcome the result gives: queued is not delivered.",
		// Only the mux assistant, in a foreground turn: MCP clients and background turns never see it.
		Interactive: true,
		Scopes:      []tb.Scope{muxai.ScopeFeedbackSend},
		Approval:    tb.ApprovalAlways,
		Annotations: tb.Annotations{OpenWorld: true},
		Input: schema(pProfile+`,"message":{"type":"string","minLength":1,"description":"What happened, in the user's words."},`+
			`"from_account":{"type":"string","description":"Account ID of the user's email account to send from."},`+
			`"subject":{"type":"string","description":"Defaults to \"`+feedback.Subject+`\"."},`+
			`"recent_logs":{"type":"boolean","default":true},"diagnostics_snapshot":{"type":"boolean","default":true},`+
			`"device_os":{"type":"boolean","default":true},"app_version":{"type":"boolean","default":true,"description":"Always included."},`+
			`"account_health":{"type":"boolean","default":true},"screenshot":{"type":"boolean","default":true},`+
			`"include_personal_data":{"type":"boolean","default":false},"request_id":{"type":"string"}`,
			"profile_id", "message"),
		Prepare: func(ctx context.Context, call *tb.Call) (*tb.Review, error) {
			card, err := c.resolveFeedback(ctx, call)
			if err != nil {
				return nil, err
			}
			raw, _ := json.Marshal(card)
			rv := &tb.Review{Summary: feedbackSummary(card), Detail: raw, ResultClass: "send_status"}
			if a, err := c.reads.GetAccount(ctx, card.AccountID); err == nil && a != nil {
				rv.Networks = []string{a.Network}
			}
			return rv, nil
		},
		Execute: func(ctx context.Context, call *tb.Call, review *tb.Review) (*tb.Result, error) {
			if !call.Approved {
				return nil, tb.Errorf(tb.ErrApprovalRequired, "the user has not approved this")
			}
			var card feedbackCard
			if err := json.Unmarshal(review.Detail, &card); err != nil {
				return nil, tb.Errorf(tb.ErrStaleReview, "the report changed; ask again")
			}
			if call.AutoApproved && card.PersonalData == "included" {
				return nil, tb.Errorf(tb.ErrDenied, "set Send messages and replies to Ask to review a feedback report that includes personal data")
			}
			rep := c.takeFeedbackReport(feedbackKey(call), card.ReportSHA256)
			if rep == nil {
				return nil, tb.Errorf(tb.ErrStaleReview, "the report changed; ask again")
			}
			// One attempt only: a failed or uncertain send is never retried here.
			it, err := c.mcpSendFeedback(store.WithNativeSendProfile(c.ctx, chatSendProfile(call.Profile)), card.AccountID, card.Subject, rep)
			if err != nil {
				return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "the feedback was not sent")
			}
			data := map[string]any{"status": "queued", "note": "Queued is not delivered.", "to": feedback.Address,
				"from": card.From, "attachment": card.Attachment, "attachment_size": card.SizeLabel}
			if it != nil {
				data["message_id"] = idStr(it.ID)
				if it.SendStatus != "" {
					data["status"] = it.SendStatus
				}
			}
			r := &tb.Result{}
			return r, r.SetData(data)
		},
	})
}

// feedbackSummary is the card's one line: recipient, sender, parts and size.
func feedbackSummary(card *feedbackCard) string {
	var parts []string
	for _, p := range []struct{ part, short string }{{"recent logs", "logs"}, {"diagnostics snapshot", "diagnostics"},
		{"device and OS", "device"}, {"network and account health", "account health"}, {"screenshot", "screenshot"}} {
		if slices.Contains(card.Included, p.part) {
			parts = append(parts, p.short)
		}
	}
	if card.PersonalData == "included" {
		parts = append(parts, "personal data")
	}
	s := "Send feedback to " + feedback.Address + " from " + card.From
	if len(parts) > 0 {
		s += " · " + strings.Join(parts, ", ")
	}
	return s + " · " + card.SizeLabel
}

func boolArg(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// resolveFeedback validates the call and describes the prepared report. The report is
// built once per exact call and reused until it is sent or expires, so the card, the
// revalidation before the tap and the send all see the same bytes.
func (c *Core) resolveFeedback(ctx context.Context, call *tb.Call) (*feedbackCard, error) {
	var in struct {
		ProfileID   string `json:"profile_id"`
		Message     string `json:"message"`
		FromAccount string `json:"from_account"`
		Subject     string `json:"subject"`
		Logs        *bool  `json:"recent_logs"`
		Diagnostics *bool  `json:"diagnostics_snapshot"`
		Device      *bool  `json:"device_os"`
		AppVersion  *bool  `json:"app_version"`
		Health      *bool  `json:"account_health"`
		Screenshot  *bool  `json:"screenshot"`
		Personal    *bool  `json:"include_personal_data"`
		RequestID   string `json:"request_id"`
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	a := feedbackArgs{message: strings.TrimSpace(in.Message), accountID: strings.TrimSpace(in.FromAccount),
		subject: strings.TrimSpace(in.Subject), screenshot: boolArg(in.Screenshot, true)}
	if a.message == "" || !utf8.ValidString(a.message) || len([]rune(a.message)) > mcpDraftMax {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "message must be 1 to %d characters", mcpDraftMax)
	}
	if a.subject == "" {
		a.subject = feedback.Subject
	}
	if strings.ContainsAny(a.subject, "\r\n") || len([]rune(a.subject)) > 300 {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "invalid subject")
	}
	a.choices = feedback.Choices{Logs: boolArg(in.Logs, true), Diagnostics: boolArg(in.Diagnostics, true),
		Device: boolArg(in.Device, true), Health: boolArg(in.Health, true), Screenshot: a.screenshot,
		IncludePersonal: boolArg(in.Personal, false)}

	from, err := c.feedbackSender(ctx, call, a.accountID)
	if err != nil {
		return nil, err
	}
	key := feedbackKey(call)
	rep, err := c.feedbackReportFor(ctx, key, a)
	if err != nil {
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "the report could not be built")
	}
	card := &feedbackCard{Action: "send_feedback", AccountID: a.accountID, From: from, To: feedback.Address,
		Subject: a.subject, Message: feedback.Redact(a.message, a.choices.IncludePersonal), Included: rep.included,
		PersonalData: "masked", Files: rep.files, Attachment: rep.zipName, AttachmentLen: len(rep.zip),
		SizeLabel: feedback.SizeLabel(len(rep.zip)), ReportSHA256: rep.digest}
	if a.choices.IncludePersonal {
		card.PersonalData = "included"
	}
	if a.choices.Logs {
		card.LogLines, card.LogFrom, card.LogTo = rep.logLines, rep.logFrom, rep.logTo
		card.Unavailable = append(card.Unavailable, "app log")
	}
	if a.screenshot {
		card.Unavailable = append(card.Unavailable, "screenshot")
	}
	return card, nil
}

// feedbackSender checks from_account against the profile's verified sending accounts. When it is
// missing or cannot send, nothing is built and the error lists the accounts that can.
func (c *Core) feedbackSender(ctx context.Context, call *tb.Call, accountID string) (string, error) {
	senders, err := c.mcpEmailSenders(chatSendProfile(call.Profile))
	if err != nil {
		return "", tb.Errorf(tb.ErrTemporarilyUnavailable, "email accounts are unavailable")
	}
	var eligible []string
	from := ""
	for _, s := range senders {
		a, err := c.reads.GetAccount(ctx, s.ID)
		if err != nil || a == nil || !call.AccountAllowed(a.Network, a.ID) {
			continue
		}
		eligible = append(eligible, s.ID+" ("+s.Address+")")
		if s.ID == accountID {
			from = s.Address
		}
	}
	if from != "" {
		return from, nil
	}
	if len(eligible) == 0 {
		return "", tb.Errorf(tb.ErrInvalidArgument, "no email account can send in this profile, so feedback cannot be sent from mux")
	}
	what := "from_account is required"
	if accountID != "" {
		what = "that account cannot send email in this profile"
	}
	return "", tb.Errorf(tb.ErrInvalidArgument, "%s; ask the user which account to send from: %s", what, strings.Join(eligible, ", "))
}

// feedbackKey identifies one exact call: the same profile and arguments reuse one report.
func feedbackKey(call *tb.Call) string {
	h := sha256.New()
	h.Write([]byte(call.Profile))
	h.Write([]byte{0})
	var args map[string]any
	if json.Unmarshal(call.Args, &args) == nil {
		delete(args, "request_id")
		b, _ := json.Marshal(args) // sorted keys
		h.Write(b)
	} else {
		h.Write(call.Args)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// feedbackReportFor returns the cached report for key, building it the first time.
func (c *Core) feedbackReportFor(ctx context.Context, key string, a feedbackArgs) (*feedbackReport, error) {
	now := c.now()
	c.mcp.mu.Lock()
	c.pruneFeedbackLocked(now)
	if rep := c.mcp.feedback[key]; rep != nil {
		c.mcp.mu.Unlock()
		return rep, nil
	}
	c.mcp.mu.Unlock()

	rep, err := c.buildFeedbackReport(ctx, a, now)
	if err != nil {
		return nil, err
	}
	c.mcp.mu.Lock()
	defer c.mcp.mu.Unlock()
	if prev := c.mcp.feedback[key]; prev != nil {
		return prev, nil
	}
	if c.mcp.feedback == nil {
		c.mcp.feedback = map[string]*feedbackReport{}
	}
	if len(c.mcp.feedback) >= feedbackReportsMax {
		oldest := ""
		for k, r := range c.mcp.feedback {
			if oldest == "" || r.built.Before(c.mcp.feedback[oldest].built) {
				oldest = k
			}
		}
		delete(c.mcp.feedback, oldest)
	}
	c.mcp.feedback[key] = rep
	return rep, nil
}

func (c *Core) pruneFeedbackLocked(now time.Time) {
	for k, r := range c.mcp.feedback {
		if now.Sub(r.built) >= feedbackReportTTL {
			delete(c.mcp.feedback, k)
		}
	}
}

// takeFeedbackReport removes and returns the report the card described, or nil if it is gone or
// differs.
func (c *Core) takeFeedbackReport(key, digest string) *feedbackReport {
	c.mcp.mu.Lock()
	defer c.mcp.mu.Unlock()
	rep := c.mcp.feedback[key]
	if rep == nil || rep.digest != digest {
		return nil
	}
	delete(c.mcp.feedback, key)
	return rep
}

// coreBuild is what Core knows of its own version: the core API version and the VCS revision the
// binary was built from, when the build recorded one.
func coreBuild() feedback.Build {
	b := feedback.Build{VersionName: Version}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				b.Commit = s.Value[:7]
			}
		}
	}
	return b
}

// buildFeedbackReport gathers what Core has, applies the choices and redaction, and zips it.
func (c *Core) buildFeedbackReport(ctx context.Context, a feedbackArgs, now time.Time) (*feedbackReport, error) {
	in := feedback.Inputs{Description: a.message, Build: coreBuild(), Platform: runtime.GOOS,
		CreatedAt: now.UTC().Format(time.RFC3339)}
	rep := &feedbackReport{built: now}
	if a.choices.Device {
		in.Device = map[string]string{"os": runtime.GOOS, "arch": runtime.GOARCH, "go": runtime.Version()}
		c.device.mu.Lock()
		if st := c.device.state; st != nil {
			in.Device["network"] = st.Network
			in.Device["screen_on"] = strconv.FormatBool(st.ScreenOn)
			in.Device["power_save"] = strconv.FormatBool(st.PowerSave)
			in.Device["charging"] = strconv.FormatBool(st.Charging)
			in.Device["idle"] = strconv.FormatBool(st.Idle)
		}
		c.device.mu.Unlock()
	}
	if a.choices.Logs {
		entries, err := c.logsTail(logsQuery{Limit: feedbackLogLines})
		if err != nil {
			in.CoreLog = []string{"(the core log could not be read)"}
		}
		for _, e := range entries {
			in.CoreLog = append(in.CoreLog, string(e.Raw))
		}
		rep.logLines = len(entries)
		if len(entries) > 0 {
			rep.logFrom, rep.logTo = entries[0].Time, entries[len(entries)-1].Time
		}
		in.Notes = append(in.Notes, "App log: not included; mux Core has no app log.")
	}
	if a.choices.Diagnostics && c.diag != nil {
		if raw, err := json.Marshal(map[string]any{"summary": c.diagnosticsSummary(), "issues": c.diag.Issues(0)}); err == nil {
			in.Diagnostics = raw
		}
	}
	if a.choices.Health {
		views, _ := c.listAccountViews(ctx)
		for _, v := range views {
			acc := feedback.Account{Network: v.Network, State: v.State}
			if v.Attention != nil {
				acc.NeedsAttention, acc.Reason = true, v.Attention.Reason
			}
			in.Accounts = append(in.Accounts, acc)
		}
	}
	if a.screenshot {
		in.Notes = append(in.Notes, "Screenshot: unavailable; mux Core has no screenshot.")
	}
	files := feedback.Files(in, a.choices)
	zip, err := feedback.Zip(files, now)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(zip)
	rep.zip, rep.zipName, rep.digest = zip, feedback.ZipName(in.CreatedAt), hex.EncodeToString(sum[:])
	rep.body = feedback.EmailBody(in.Build) + feedback.Redact(a.message, a.choices.IncludePersonal) + "\n"
	rep.included = feedback.Included(in, a.choices)
	for _, f := range files {
		rep.files = append(rep.files, feedbackFileInfo{Name: f.Name, Size: f.Size()})
	}
	return rep, nil
}
