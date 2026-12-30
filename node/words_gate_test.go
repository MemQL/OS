package main

// words_gate_test.go -- that whatever words a change is approved in go through the one rule for
// lines that are too long, discovery.Lines. The door for assistants refuses a longer line, so
// without it a long name or sentence would keep a change from ever being approved.

import (
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// Each of these is read with the longest names and sentences in a test of its app, which are
// TestTheLongestWordsOfTheTeamHaveRoom and TestNoNameCanHideWhatIsApproved in people, and what
// calls fits in fleet.
var readWithTheLongestWords = strings.Fields(`fleetLendSays fleetRemoveSays peopleGroupAddSays peopleGroupArchiveSays
	peopleGroupRenameSays peopleInviteSays peopleSetRoleSays teamBringBackSays teamInviteSays teamKeepSays teamPersonPermissionsSetSays
	teamPersonRolesSetSays teamRemoveSays teamRoleDeleteSays teamRoleResetSays teamRoleSaveSays`)

func TestTheWordsOfEveryChangeHaveRoom(t *testing.T) {
	t.Setenv("MEMQL_DSL_PATH", "")
	if _, _, err := memql.LoadUnifiedConceptsWithSkips(slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	var there []string
	for name := range discoverytest.Instance(t, auth.RoleOwner, false, "").Functions().Snapshot() {
		if _, call, _ := strings.Cut(name, "."); strings.HasSuffix(call, "Says") {
			there = append(there, call)
		}
	}
	slices.Sort(there)
	if !slices.Equal(there, readWithTheLongestWords) {
		t.Errorf("the words of changes are\n%q, and read with the longest names are\n%q\nSend the details of a new one through discovery.Lines, test it with the longest names in its app, and name it here", there, readWithTheLongestWords)
	}
}
