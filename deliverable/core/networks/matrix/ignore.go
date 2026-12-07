//go:build goolm

package matrix

import (
	"context"
	"errors"
	"fmt"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

var _ bridgev2.UserBlockingNetworkAPI = (*MatrixClient)(nil)

// HandleMatrixBlockUser ignores or unignores the other user of a direct chat with the account's
// m.ignored_user_list (people.md "On the network", matrix.md "Ignoring"): the user's own tap,
// never a report. The homeserver then stops delivering that user's events to the account.
func (c *MatrixClient) HandleMatrixBlockUser(ctx context.Context, msg *bridgev2.MatrixBlockUser) error {
	if msg.Content.ReportSpam {
		return errors.New("mux never reports on Matrix")
	}
	if msg.Portal == nil || msg.Portal.RoomType != database.RoomTypeDM || msg.Portal.OtherUserID == "" {
		return bridgev2.ErrNonDMBlockUser
	}
	target := id.UserID(msg.Portal.OtherUserID)
	if _, _, err := target.Parse(); err != nil {
		return fmt.Errorf("not a Matrix user: %w", err)
	}
	if target == c.cli.UserID {
		return errors.New("you can't ignore yourself")
	}
	return setIgnored(ctx, c.cli, target, msg.Content.Block)
}

// setIgnored reads the whole ignore list and writes it back with target added or removed, so the
// users the account ignored elsewhere stay ignored.
func setIgnored(ctx context.Context, cli *mautrix.Client, target id.UserID, ignore bool) error {
	var list event.IgnoredUserListEventContent
	if err := cli.GetAccountData(ctx, event.AccountDataIgnoredUserList.Type, &list); err != nil && !errors.Is(err, mautrix.MNotFound) {
		return fmt.Errorf("read the ignore list: %w", err)
	}
	if list.IgnoredUsers == nil {
		list.IgnoredUsers = map[id.UserID]event.IgnoredUser{}
	}
	if _, has := list.IgnoredUsers[target]; has == ignore {
		return nil
	}
	if ignore {
		list.IgnoredUsers[target] = event.IgnoredUser{}
	} else {
		delete(list.IgnoredUsers, target)
	}
	if err := cli.SetAccountData(ctx, event.AccountDataIgnoredUserList.Type, &list); err != nil {
		return fmt.Errorf("write the ignore list: %w", err)
	}
	return nil
}
