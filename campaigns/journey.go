package campaigns

// journey.go -- the runs of an organization's email automations: how far one
// scan of them reads, and the id of a person's run of one automation for one
// membership.

import "time"

// journeyDuePages is how many pages, of 100 runs each, one scan of runs reads.
// A scan with pages left after them has not finished, and decides nothing.
const journeyDuePages = 5

// journeyEnrollmentID is the id of a person's run of an automation, derived
// from the automation, the person and when their membership began: every
// replica derives the same one, and a membership started again is a new run.
// The ids are taken bare and the time in UTC, so any spelling of the same
// three gives the same id.
func journeyEnrollmentID(journeyID, recipientID string, joinedAt time.Time) string {
	return sha256Hex("campaign-journey-enrollment\x00" + bare(journeyID) + "\x00" + bare(recipientID) + "\x00" + joinedAt.UTC().Format(time.RFC3339Nano))
}
