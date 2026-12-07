package api

import (
	"encoding/json"
	"errors"
	"strconv"

	"most/core/store"
)

// Person actions in mux (people.md "Hiding, blocking and forgetting"): Hide, Block in mux and
// Forget, and the Hidden and blocked list. None of them reaches a network.

type personActionParams struct {
	PersonID      int64    `json:"person_id"`
	Mark          string   `json:"mark"`
	On            bool     `json:"on"`
	Identities    []string `json:"identities"`
	DeleteHistory bool     `json:"delete_history"`
	ProfileID     string   `json:"profile_id"`
	Network       string   `json:"network"`
	AccountID     string   `json:"account_id"`
	IdentityID    int64    `json:"identity_id"`
}

func (c *Core) handlePersonActions(method string, params json.RawMessage) (result any, ok bool, err error) {
	switch method {
	case "person.marks", "person.mark", "person.marked", "person.unmark_identities",
		"person.forget_plan", "person.forget", "person.actions", "person.connect_options", "person.connect":
	default:
		return nil, false, nil
	}
	p, err := parse[personActionParams](params)
	if err != nil {
		return nil, true, err
	}
	ctx := c.ctx
	switch method {
	case "person.marks":
		st, err := c.Store.PersonMarkOf(ctx, p.PersonID)
		return st, true, err
	case "person.mark":
		return c.setPersonMark(p.PersonID, p.Mark, p.On)
	case "person.marked":
		people, err := c.Store.MarkedPeople(ctx)
		if people == nil {
			people = []*store.MarkedPerson{}
		}
		return map[string]any{"people": people}, true, err
	case "person.unmark_identities":
		if err = c.Store.UnmarkIdentities(ctx, p.Identities, p.Mark); err != nil {
			return nil, true, err
		}
		c.personMarksChanged()
		return map[string]any{}, true, nil
	case "person.forget_plan":
		plan, err := c.Store.PlanForget(ctx, p.PersonID)
		return plan, true, err
	case "person.forget":
		return c.forgetPerson(p.PersonID, p.DeleteHistory)
	case "person.connect_options":
		opts, err := c.connectOptions(p.PersonID, p.ProfileID)
		return map[string]any{"options": opts}, true, err
	case "person.connect":
		res, err := c.connectPerson(p.PersonID, p.ProfileID, p.Network, p.AccountID, p.IdentityID)
		return res, true, err
	case "person.actions":
		actions, err := c.Store.PersonActions(ctx, p.PersonID)
		return map[string]any{"actions": actions}, true, err
	}
	return nil, true, nil
}

// setPersonMark hides, blocks or undoes either, then refreshes what the marks change.
func (c *Core) setPersonMark(personID int64, mark string, on bool) (any, bool, error) {
	if mark != store.MarkHidden && mark != store.MarkBlocked {
		return nil, true, errors.New("mark must be hidden or blocked")
	}
	ctx := c.ctx
	var err error
	if on {
		err = c.Store.MarkPerson(ctx, personID, mark)
	} else {
		err = c.Store.UnmarkPerson(ctx, personID, mark)
	}
	if err != nil {
		return nil, true, err
	}
	// A blocked person's thread is archived, and stays archived after Unblock (people.md
	// "Block in mux").
	if mark == store.MarkBlocked {
		if err = c.Store.ArchiveThreadAt(ctx, personThreadID(personID), c.now().UnixMilli()); err != nil {
			return nil, true, err
		}
	}
	c.personMarksChanged()
	st, err := c.Store.PersonMarkOf(ctx, personID)
	return st, true, err
}

func (c *Core) forgetPerson(personID int64, deleteHistory bool) (any, bool, error) {
	res, err := c.Store.ForgetPerson(c.ctx, personID, deleteHistory)
	if err != nil {
		return nil, true, err
	}
	if c.graph != nil {
		if gerr := c.graph.ForgetIdentities(c.ctx, res.Forgotten); gerr != nil {
			c.log.Warn().Err(gerr).Msg("Graph could not forget a person's identities")
		}
	}
	for _, conv := range res.DeletedChats {
		c.publish(map[string]any{"type": "conversation.deleted", "conversation_id": conv})
	}
	c.personMarksChanged()
	return res, true, nil
}

// personMarksChanged refreshes the hub, the grouping and its suggestions after a mark or Forget.
func (c *Core) personMarksChanged() {
	c.markPeopleDirty()
	c.publishHubChanged()
	c.publish(map[string]any{"type": "people.marks_changed"})
}

func personThreadID(personID int64) string { return "p:" + strconv.FormatInt(personID, 10) }
