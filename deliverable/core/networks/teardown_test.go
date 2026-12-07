package networks

import "time"

// testBridgeStopTimeout bounds the bridge shutdown in test cleanup. It is generous so a loaded
// machine still disconnects every login before the database closes and the test's temporary
// directory is removed; a short timeout left goroutines writing into it ("directory not empty").
const testBridgeStopTimeout = 30 * time.Second
