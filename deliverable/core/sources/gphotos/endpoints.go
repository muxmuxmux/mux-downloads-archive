package gphotos

import "most/core/sources/exports"

// TakeoutEndpoints are the exact HTTPS origins allowed to serve a Takeout archive. Account
// password and re-authentication pages are handled in the browser.
var TakeoutEndpoints = exports.Endpoints{
	Downloads: []string{"takeout.google.com", "takeout-download.usercontent.google.com", "usercontent.google.com"},
	SignIn:    []string{"accounts.google.com"},
}
