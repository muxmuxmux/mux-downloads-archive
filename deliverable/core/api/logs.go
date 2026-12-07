package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/rs/zerolog"
)

// logTailBytes bounds how much of the log a Logs screen request reads.
const logTailBytes = 4 << 20

// LogEntry is one line of the core log, for the Logs screen (login-and-health.md).
type LogEntry struct {
	Time    string          `json:"time"`
	Level   string          `json:"level"`
	Network string          `json:"network,omitempty"`
	Message string          `json:"message"`
	Error   string          `json:"error,omitempty"`
	Raw     json.RawMessage `json:"raw"`
}

type logsQuery struct {
	// Network keeps one bridge's entries; "core" keeps entries no bridge wrote; empty keeps all.
	Network  string `json:"network"`
	MinLevel string `json:"min_level"`
	Limit    int    `json:"limit"`
}

func (c *Core) logPath() string { return filepath.Join(c.cfg.DataDir, "logs", "most.log") }

// logsTail returns the newest matching entries, oldest first.
func (c *Core) logsTail(q logsQuery) ([]LogEntry, error) {
	if q.Limit <= 0 || q.Limit > 2000 {
		q.Limit = 500
	}
	minLevel := zerolog.TraceLevel
	if q.MinLevel != "" {
		if l, err := zerolog.ParseLevel(q.MinLevel); err == nil {
			minLevel = l
		}
	}
	data, err := readTail(c.logPath(), logTailBytes)
	if err != nil {
		return nil, err
	}
	entries := make([]LogEntry, 0, q.Limit)
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		var f struct {
			Time    string `json:"time"`
			Level   string `json:"level"`
			Network string `json:"network"`
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		if json.Unmarshal(line, &f) != nil {
			continue // the first line of a tail read is usually cut
		}
		if q.Network == "core" && f.Network != "" || q.Network != "" && q.Network != "core" && f.Network != q.Network {
			continue
		}
		if l, err := zerolog.ParseLevel(f.Level); err == nil && l < minLevel {
			continue
		}
		entries = append(entries, LogEntry{Time: f.Time, Level: f.Level, Network: f.Network,
			Message: f.Message, Error: f.Error, Raw: json.RawMessage(bytes.Clone(line))})
	}
	if len(entries) > q.Limit {
		entries = entries[len(entries)-q.Limit:]
	}
	return entries, nil
}

// readTail reads the newest n bytes, using closed segments when necessary.
func readTail(path string, n int64) ([]byte, error) {
	cur, err := tailOf(path, n)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if int64(len(cur)) >= n {
		return cur, nil
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	type segment struct {
		name     string
		modified int64
	}
	var closed []segment
	for _, entry := range entries {
		name := entry.Name()
		if !closedLogName(filepath.Base(path), name) {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			closed = append(closed, segment{name, info.ModTime().UnixNano()})
		}
	}
	sort.Slice(closed, func(i, j int) bool {
		if closed[i].modified == closed[j].modified {
			return closed[i].name > closed[j].name
		}
		return closed[i].modified > closed[j].modified
	})
	for _, item := range closed {
		rest := n - int64(len(cur))
		if rest <= 0 {
			break
		}
		if prev, err := tailOf(filepath.Join(filepath.Dir(path), item.name), rest); err == nil {
			cur = append(prev, cur...)
		}
	}
	return cur, nil
}

func closedLogName(base, name string) bool {
	if name == base+".1" {
		return true
	}
	tail, ok := strings.CutPrefix(name, base+".closed-")
	if !ok || tail == "" {
		return false
	}
	for _, digit := range tail {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func tailOf(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := fi.Size() - n
	if off < 0 {
		off = 0
	}
	if _, err = f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

// setDebugLogging raises or restores the log detail for the core and every bridge until restart.
func (c *Core) setDebugLogging(on bool) {
	if on {
		c.logLevel.Store(int32(zerolog.DebugLevel))
	} else {
		c.logLevel.Store(int32(c.baseLevel))
	}
	c.log.Info().Bool("debug", on).Msg("Log detail changed")
}

func (c *Core) debugLogging() bool { return zerolog.Level(c.logLevel.Load()) <= zerolog.DebugLevel }

// levelWriter drops lines below a level that can change at runtime. Error lines a network declares
// benign (networks.Network.BenignErrors) are written at debug level instead.
type levelWriter struct {
	w      io.Writer
	min    *atomic.Int32
	benign [][]string
}

func (lw *levelWriter) Write(p []byte) (int, error) { return lw.w.Write(p) }

func (lw *levelWriter) WriteLevel(l zerolog.Level, p []byte) (int, error) {
	if l == zerolog.ErrorLevel && lw.isBenign(p) {
		l = zerolog.DebugLevel
		p = bytes.Replace(p, []byte(`"level":"error"`), []byte(`"level":"debug"`), 1)
	}
	if l < zerolog.Level(lw.min.Load()) {
		return len(p), nil
	}
	return lw.w.Write(p)
}

func (lw *levelWriter) isBenign(p []byte) bool {
	for _, texts := range lw.benign {
		all := true
		for _, t := range texts {
			if !bytes.Contains(p, []byte(t)) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// closedSafeFile drops writes once the log file is closed, so a late line from a connector's
// goroutine after Shutdown is not an error.
type closedSafeFile struct {
	mu            sync.Mutex
	f             *os.File
	closed        bool
	path          string
	size          int64
	rotationBytes int64
}

func (c *closedSafeFile) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return len(p), nil
	}
	originalLen := len(p)
	if c.rotationBytes > 0 {
		if int64(len(p)) > c.rotationBytes {
			p = []byte("{\"level\":\"warn\",\"message\":\"Oversized diagnostic entry omitted\"}\n")
			if int64(len(p)) > c.rotationBytes {
				return originalLen, nil
			}
		}
		if c.size > 0 && int64(len(p)) > c.rotationBytes-c.size && !c.rotate() {
			// The active log stays in place. Retry rotation on the next line.
			return originalLen, nil
		}
	}
	if c.f == nil {
		f, err := os.OpenFile(c.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return 0, err
		}
		c.f = f
		if info, err := f.Stat(); err == nil {
			c.size = info.Size()
		}
	}
	n, err := c.f.Write(p)
	c.size += int64(n)
	if err == nil && n == len(p) {
		return originalLen, nil
	}
	return n, err
}

func (c *closedSafeFile) rotate() bool {
	reserved, err := os.CreateTemp(filepath.Dir(c.path), ".most-log-rotate-")
	if err != nil {
		return false
	}
	reservation := reserved.Name()
	name := c.path + ".closed-" + strings.TrimPrefix(filepath.Base(reservation), ".most-log-rotate-")
	_ = reserved.Close()
	defer os.Remove(reservation)
	if c.f != nil {
		_ = c.f.Close()
		c.f = nil
	}
	// Publish an immutable segment only after its writer is closed. Its
	// unique name is never reused, so the Android cache can evict it safely.
	if err := os.Rename(c.path, name); err != nil {
		return false
	}
	c.size = 0
	return true
}

func (c *closedSafeFile) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.f == nil {
		return nil
	}
	return c.f.Close()
}
