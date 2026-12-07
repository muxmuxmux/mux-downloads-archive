// Command mostd is a headless host for the most core, for development on macOS and the Phase 0 spike.
//
// It reads commands from stdin, one per line:
//
//	{"method": "...", "params": {...}}   a raw API request; the JSON response is printed
//	networks                             list linked networks and their login flows
//	telegram <api_id> <api_hash>         save Telegram app keys and start Telegram
//	login <network> [flow_id]            run a login interactively (QR codes print in the terminal)
//	accounts                             list accounts and their health
//	hub                                  list conversations by last activity
//	items <conversation_id>              show the latest items of a conversation
//	send <conversation_id> <text>        send a text message (always typed by a human)
//	search <query>                       full-text search
//	quit
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/skip2/go-qrcode"

	"most/core/api"
	"most/core/store"
)

func main() {
	home, _ := os.UserHomeDir()
	dataDir := flag.String("data", filepath.Join(home, ".local", "share", "most-dev"), "data directory")
	nets := flag.String("networks", "", "comma-separated networks to run (default: all linked)")
	logLevel := flag.String("log", "info", "log level")
	quietEvents := flag.Bool("quiet-events", false, "do not print events")
	flag.Parse()

	cfg := api.Config{DataDir: *dataDir, LogLevel: *logLevel, LogStderr: true, DeviceName: "mux development"}
	if *nets != "" {
		cfg.Networks = strings.Split(*nets, ",")
	}
	core, err := api.New(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "init:", err)
		os.Exit(1)
	}
	if !*quietEvents {
		core.SetEventHandler(func(data []byte) {
			var evt struct {
				Type string `json:"type"`
				Item *store.Item
			}
			_ = json.Unmarshal(data, &evt)
			if evt.Type == "item.added" && evt.Item != nil {
				fmt.Printf("event: new item in %d: %s\n", evt.Item.ConversationID, evt.Item.Summary)
				return
			}
			fmt.Printf("event: %s\n", data)
		})
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		core.Shutdown()
		os.Exit(0)
	}()

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	fmt.Println("mostd ready; data in", *dataDir)
	for in.Scan() {
		line := strings.TrimSpace(in.Text())
		if line == "" {
			continue
		}
		if line == "quit" || line == "exit" {
			break
		}
		run(core, in, line)
	}
	core.Shutdown()
}

func call(core *api.Core, method string, params any) (json.RawMessage, error) {
	p, _ := json.Marshal(params)
	req, _ := json.Marshal(map[string]any{"method": method, "params": json.RawMessage(p)})
	var resp struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := json.Unmarshal(core.Call(req), &resp); err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Result, nil
}

func printJSON(raw json.RawMessage) {
	var v any
	_ = json.Unmarshal(raw, &v)
	out, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(out))
}

func run(core *api.Core, in *bufio.Scanner, line string) {
	if strings.HasPrefix(line, "{") {
		fmt.Println(string(core.Call([]byte(line))))
		return
	}
	fields := strings.Fields(line)
	cmd, args := fields[0], fields[1:]
	var res json.RawMessage
	var err error
	switch cmd {
	case "networks":
		res, err = call(core, "networks.list", nil)
	case "accounts":
		res, err = call(core, "accounts.list", nil)
	case "telegram":
		if len(args) != 2 {
			err = fmt.Errorf("usage: telegram <api_id> <api_hash>")
			break
		}
		apiID, _ := strconv.Atoi(args[0])
		res, err = call(core, "telegram.configure", map[string]any{"api_id": apiID, "api_hash": args[1]})
	case "hub":
		res, err = call(core, "hub.list", map[string]any{"limit": 50})
		if err == nil {
			var convs []store.Conversation
			_ = json.Unmarshal(res, &convs)
			for _, c := range convs {
				fmt.Printf("%5d %-9s %-30.30s %3d unread  %s\n", c.ID, c.Network, c.Title, c.UnreadCount, firstLine(c.Preview))
			}
			return
		}
	case "items":
		if len(args) != 1 {
			err = fmt.Errorf("usage: items <conversation_id>")
			break
		}
		convID, _ := strconv.ParseInt(args[0], 10, 64)
		res, err = call(core, "channel.items", map[string]any{"conversation_id": convID, "limit": 30})
		if err == nil {
			var items []store.Item
			_ = json.Unmarshal(res, &items)
			for _, it := range items {
				who := it.SenderName
				if it.FromMe {
					who = "me"
				}
				fmt.Printf("%s %-16.16s %s %s\n", time.UnixMilli(it.TS).Format("01-02 15:04"), who, it.Summary, it.SendStatus)
			}
			return
		}
	case "send":
		if len(args) < 2 {
			err = fmt.Errorf("usage: send <conversation_id> <text>")
			break
		}
		convID, _ := strconv.ParseInt(args[0], 10, 64)
		res, err = call(core, "channel.send", map[string]any{"conversation_id": convID, "text": strings.Join(args[1:], " ")})
	case "search":
		res, err = call(core, "search", map[string]any{"query": strings.Join(args, " ")})
	case "login":
		if len(args) < 1 {
			err = fmt.Errorf("usage: login <network> [flow_id]")
			break
		}
		flow := ""
		if len(args) > 1 {
			flow = args[1]
		}
		err = interactiveLogin(core, in, args[0], flow)
		if err == nil {
			fmt.Println("login complete")
			return
		}
	default:
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	if res != nil {
		printJSON(res)
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func interactiveLogin(core *api.Core, in *bufio.Scanner, network, flow string) error {
	res, err := call(core, "login.start", map[string]any{"network": network, "flow_id": flow})
	for {
		if err != nil {
			return err
		}
		var step api.LoginStepResponse
		if err = json.Unmarshal(res, &step); err != nil {
			return err
		}
		if step.Done {
			return nil
		}
		s := step.Step
		if s.Instructions != "" {
			fmt.Println(s.Instructions)
		}
		switch s.Type {
		case "display_and_wait":
			p := s.DisplayAndWaitParams
			if p.Type == "qr" {
				if qr, qerr := qrcode.New(p.Data, qrcode.Low); qerr == nil {
					fmt.Println(qr.ToSmallString(false))
				}
			} else if p.Data != "" {
				fmt.Printf("\n    %s\n\n", p.Data)
			}
			fmt.Println("waiting…")
			res, err = call(core, "login.wait", map[string]any{"login_id": step.LoginID, "step_id": s.StepID})
		case "user_input":
			input := map[string]string{}
			for _, f := range s.UserInputParams.Fields {
				fmt.Printf("%s (%s): ", f.Name, f.Description)
				if !in.Scan() {
					return fmt.Errorf("input closed")
				}
				input[f.ID] = strings.TrimSpace(in.Text())
			}
			res, err = call(core, "login.submit", map[string]any{"login_id": step.LoginID, "step_id": s.StepID, "input": input})
		case "cookies":
			fmt.Printf("Open %s in a browser, log in, then paste a JSON object with these fields:", s.CookiesParams.URL)
			for _, f := range s.CookiesParams.Fields {
				fmt.Printf(" %s", f.ID)
			}
			fmt.Print("\n> ")
			if !in.Scan() {
				return fmt.Errorf("input closed")
			}
			input := map[string]string{}
			if err = json.Unmarshal([]byte(in.Text()), &input); err != nil {
				return err
			}
			res, err = call(core, "login.submit", map[string]any{"login_id": step.LoginID, "step_id": s.StepID, "input": input})
		default:
			return fmt.Errorf("unsupported step %s", s.Type)
		}
	}
}
