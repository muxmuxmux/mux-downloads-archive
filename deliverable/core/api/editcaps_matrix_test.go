//go:build goolm && !no_matrix

package api

import (
	"testing"

	"maunium.net/go/mautrix/bridgev2/database"

	"most/core/networks/matrix"
)

// TestEditCapabilitiesMatrix: Matrix edits the user's own messages with no limit (matrix.md
// "Messages").
func TestEditCapabilitiesMatrix(t *testing.T) {
	checkEditCases(t, []editCase{
		{"Matrix DM", "matrix", &matrix.MatrixClient{}, testPortal(database.RoomTypeDM, "!r:example.org", nil), true, 0, 0},
	})
}
