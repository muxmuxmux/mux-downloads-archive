package api

import (
	"testing"

	"most/core/sources/github"
)

func TestGitHubInboxCadenceDefaultAndOverrides(t *testing.T) {
	for _, tc := range []struct {
		global, account github.PollCadence
		isDefault       bool
		mode, effective github.PollCadence
	}{
		{"", "", true, github.PollDefault, github.PollDefault},
		{"", "", false, "", github.PollDefault},
		{github.PollWeekly, "", false, "", github.PollWeekly},
		{github.PollOff, github.PollDefault, false, github.PollDefault, github.PollDefault},
		{github.PollWeekly, github.PollOnDemand, false, github.PollOnDemand, github.PollOnDemand},
	} {
		if mode, effective := githubInboxModes(tc.global, tc.account, tc.isDefault); mode != tc.mode || effective != tc.effective {
			t.Fatalf("settings %+v resolved to %s, %s", tc, mode, effective)
		}
	}
}
