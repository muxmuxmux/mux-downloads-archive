package muxai

import (
	"bufio"
	"io"
	"strings"
)

// maxSSELine bounds one server-sent event line.
const maxSSELine = 4 << 20

// readSSE calls fn with each event's name and joined data lines until the stream ends, fn
// returns false, or the provider sends the Chat Completions "[DONE]" sentinel.
func readSSE(r io.Reader, fn func(event, data string) bool) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxSSELine)
	var event string
	var data []string
	flush := func() bool {
		if len(data) == 0 {
			event = ""
			return true
		}
		d := strings.Join(data, "\n")
		ev := event
		event, data = "", data[:0]
		if d == "[DONE]" {
			return false
		}
		return fn(ev, d)
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if !flush() {
				return nil
			}
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(line[len("event:"):])
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(line[len("data:"):], " "))
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	flush()
	return nil
}

func readFull(r io.Reader, buf []byte) (int, error) {
	n, err := io.ReadFull(r, buf)
	if err == io.ErrUnexpectedEOF || err == io.EOF {
		err = nil
	}
	return n, err
}
