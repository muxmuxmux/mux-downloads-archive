package localmx

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/knowledge"
)

// ghostProfileKey is the extra profile key the patched connectors export display fields under
// (contact-fields.md "Live profile fields").
const ghostProfileKey = "io.most.profile"

// ghostProfilePredicates maps a field of the ghostProfileKey object to its provider fact.
var ghostProfilePredicates = map[string]string{
	"title":      "employment.title",
	"company":    "employment.company",
	"occupation": "employment.occupation",
	"headline":   "profile.headline",
	"pronouns":   "profile.pronouns",
	"bio":        "profile.bio",
	"location":   "profile.location",
	"timezone":   "profile.timezone",
	"verified":   "profile.verified",
}

// ghostProfileFields lists the ghostProfileKey fields in a stable order.
var ghostProfileFields = []string{"title", "company", "occupation", "headline", "pronouns", "bio", "location", "timezone", "verified"}

// ghostProfileFacts reads the display fields of a ghost's extra profile: the standard m.tz time
// zone and the ghostProfileKey object. They are display evidence only, never identity keys.
func ghostProfileFacts(raw []byte) []knowledge.Fact {
	var meta struct {
		TZ      string          `json:"m.tz"`
		Profile json.RawMessage `json:"io.most.profile"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return nil
	}
	fields := map[string]any{}
	if len(meta.Profile) > 0 && json.Unmarshal(meta.Profile, &fields) != nil {
		fields = map[string]any{}
	}
	if _, ok := fields["timezone"]; !ok && meta.TZ != "" {
		fields["timezone"] = meta.TZ
	}
	var facts []knowledge.Fact
	for _, field := range ghostProfileFields {
		var value string
		switch v := fields[field].(type) {
		case string:
			value = strings.TrimSpace(v)
		case bool:
			if v {
				value = "Verified"
			}
		}
		if field == "verified" && value != "" {
			value = "Verified"
		}
		if value == "" || len(value) > 1024 || !utf8.ValidString(value) || strings.ContainsRune(value, '\x00') {
			continue
		}
		facts = append(facts, knowledge.Fact{Predicate: ghostProfilePredicates[field], ValueType: "text", Value: value})
	}
	return facts
}

// recordGhostProfile stores a ghost's display fields for every account of this network that
// knows the identity. An account that meets the identity later gets them from the stored ghost
// when the member joins (applyMember).
func (c *Connector) recordGhostProfile(ctx context.Context, identityID int64, ghost networkid.UserID, facts []knowledge.Fact) {
	if len(facts) == 0 {
		return
	}
	sources, err := c.Store.IdentitySources(ctx, []int64{identityID})
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, src := range sources[identityID] {
		if seen[src.AccountID] {
			continue
		}
		seen[src.AccountID] = true
		_, _ = c.Store.RecordProviderProfile(ctx, src.AccountID, c.Network, string(ghost), facts)
	}
}

// recordStoredGhostProfile applies the display fields of the bridge's stored ghost, so an
// account that first meets an identity in a chat gets the fields bridgev2 delivered earlier.
func (c *Connector) recordStoredGhostProfile(ctx context.Context, identityID int64, ghost networkid.UserID) {
	if c.Bridge == nil || c.Bridge.DB == nil {
		return
	}
	g, err := c.Bridge.GetExistingGhostByID(ctx, ghost)
	if err != nil || g == nil || len(g.ExtraProfile) == 0 {
		return
	}
	raw, err := json.Marshal(g.ExtraProfile)
	if err != nil {
		return
	}
	c.recordGhostProfile(ctx, identityID, ghost, ghostProfileFacts(raw))
}
