package api

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"most/core/people"
	"most/core/store"
)

var blastToken = regexp.MustCompile(`\{([A-Za-z][A-Za-z0-9_]*)\}`)

var blastTokenOrder = []string{
	"greeting_name", "recipient_name", "first_name", "recipient_phone", "recipient_email", "group_name", "network_name",
}

func (c *Core) resolveBlastTexts(body string, rows []*broadcastPreviewRecipient, lanes []*store.BroadcastRecipient, out *blastPreview) error {
	all := map[string]int{}
	values := make([]map[string]string, len(rows))
	for i, lane := range lanes {
		if lane == nil {
			continue
		}
		fields, err := c.blastFields(lane)
		if err != nil {
			return err
		}
		values[i] = fields
		for field := range fields {
			all[field]++
		}
	}
	for _, field := range blastTokenOrder {
		if len(lanes) != 0 && all[field] == len(lanes) {
			out.AvailableTokens = append(out.AvailableTokens, field)
		}
	}
	tokens := blastToken.FindAllStringSubmatch(body, -1)
	invalid := ""
	for _, token := range tokens {
		if all[token[1]] != len(lanes) {
			invalid = token[0]
			break
		}
	}
	var crossesNetwork bool
	for i, row := range rows {
		if lanes[i] == nil {
			row.Text = body
			continue
		}
		fields := values[i]
		row.Text = blastToken.ReplaceAllStringFunc(body, func(raw string) string {
			field := raw[1 : len(raw)-1]
			if value := fields[field]; value != "" {
				if (field == "recipient_email" && !isEmailNetwork(row.Network)) ||
					(field == "recipient_phone" && row.Network != "gmessages" && row.Network != "sms") {
					crossesNetwork = true
				}
				return value
			}
			return raw
		})
		lanes[i].Text = row.Text
		switch {
		case invalid != "":
			row.Eligible, row.Reason = false, fmt.Sprintf("%s is not available for every reviewed destination", invalid)
		case !isEmailNetwork(row.Network) && strings.HasPrefix(row.Text, "!"+row.Network):
			row.Eligible, row.Reason = false, "A Blast cannot send a bridge command"
		}
	}
	if invalid != "" {
		out.Warnings = append(out.Warnings, fmt.Sprintf("Remove %s or choose routes where its value is known for everyone.", invalid))
	}
	if crossesNetwork {
		out.Warnings = append(out.Warnings, "This text shares a recipient’s phone number or email on another network.")
	}
	return nil
}

func blastDisplayFields(lane *store.BroadcastRecipient) map[string]string {
	vals := map[string]string{}
	if name := blastNetworkName(lane.Network); name != "" {
		vals["network_name"] = name
	}
	if lane.PersonID == nil {
		vals["greeting_name"] = "everyone"
		if lane.Name != "Unnamed group" {
			vals["group_name"] = lane.Name
		}
		return vals
	}
	if name := strings.TrimSpace(lane.Name); name != "" && name != "Unnamed person" &&
		people.NormalizeEmail(name) == "" && people.NormalizePhone(name, "") == "" {
		vals["recipient_name"], vals["greeting_name"], vals["first_name"] = name, firstName(name), firstName(name)
	}
	return vals
}

func (c *Core) blastFields(lane *store.BroadcastRecipient) (map[string]string, error) {
	vals := blastDisplayFields(lane)
	if lane.PersonID == nil {
		return vals, nil
	}
	if route, ok := parseBlastAddress(lane.AddressRoute); ok {
		if route.Kind == directPhone {
			vals["recipient_phone"] = route.Address
		} else if route.Kind == directEmail {
			vals["recipient_email"] = route.Address
		}
		return vals, nil
	}
	phone, err := c.blastIdentityField(c.ctx, *lane.PersonID, lane.ConversationID, "phone")
	if err != nil {
		return nil, err
	}
	if phone != "" {
		vals["recipient_phone"] = phone
	}
	email := lane.EmailAddress
	if email == "" {
		email, err = c.blastIdentityField(c.ctx, *lane.PersonID, lane.ConversationID, "email")
		if err != nil {
			return nil, err
		}
	}
	if email != "" {
		vals["recipient_email"] = email
	}
	return vals, nil
}

// Prefer a real key carried by the exact non-self participant. Otherwise use a single normalized
// key from the person's linked identities. Conflicting keys never select an arbitrary address.
func (c *Core) blastIdentityField(ctx context.Context, personID, conversationID int64, kind string) (string, error) {
	rows, err := c.Store.DB.QueryContext(ctx, `SELECT k.value, EXISTS (SELECT 1 FROM most_conversation_identity ci
		WHERE ci.conversation_id = ? AND ci.identity_id = k.identity_id)
		FROM most_person_identity pi JOIN most_identity_key k ON k.identity_id = pi.identity_id
		WHERE pi.person_id = ? AND k.type = ?`, conversationID, personID, kind)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	all, route := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var raw string
		var inRoute bool
		if err = rows.Scan(&raw, &inRoute); err != nil {
			return "", err
		}
		var val string
		if kind == "phone" && strings.HasPrefix(raw, "+") {
			val = people.NormalizePhone(raw, "")
		} else if kind == "email" {
			val = people.NormalizeEmail(raw)
		}
		if val != "" {
			all[val] = true
			if inRoute {
				route[val] = true
			}
		}
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	if len(route) > 0 {
		all = route
	}
	if len(all) == 1 {
		for val := range all {
			return val, nil
		}
	}
	return "", nil
}
