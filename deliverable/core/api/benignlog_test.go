package api

import (
	"bytes"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"

	"most/core/networks"
)

// TestBenignErrorsDemoted: an error line a network declares benign, such as Discord's provisioning
// notice at start, is written at debug level, so it is hidden at info and never counts as an error.
// Other error lines are untouched.
func TestBenignErrorsDemoted(t *testing.T) {
	var buf bytes.Buffer
	var lvl atomic.Int32
	lvl.Store(int32(zerolog.InfoLevel))
	lw := &levelWriter{w: &buf, min: &lvl, benign: networks.BenignErrors()}
	log := zerolog.New(lw).Level(zerolog.DebugLevel)
	discord := log.With().Str("network", "discord").Logger()
	notice := func(l zerolog.Logger) {
		l.Err(errors.New("matrix connector doesn't support provisioning; not setting up")).Msg("Failed to set up provisioning API, proceeding")
	}

	notice(discord)
	if buf.Len() != 0 {
		t.Fatalf("benign line written at info: %s", buf.String())
	}
	lvl.Store(int32(zerolog.DebugLevel))
	notice(discord)
	if got := buf.String(); !strings.Contains(got, `"level":"debug"`) || strings.Contains(got, `"level":"error"`) {
		t.Fatalf("benign line = %s", got)
	}

	buf.Reset()
	lvl.Store(int32(zerolog.InfoLevel))
	notice(log.With().Str("network", "slack").Logger())
	discord.Err(errors.New("boom")).Msg("Failed to set up provisioning API, proceeding")
	if n := strings.Count(buf.String(), `"level":"error"`); n != 2 {
		t.Fatalf("other error lines changed: %s", buf.String())
	}
}
