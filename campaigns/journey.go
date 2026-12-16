package campaigns

// journey.go -- the runs of an organization's email automations: how far one
// scan of them reads, the id of a person's run of one automation for one
// membership, and the request each step of a run sends its email under.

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

// journeyRequestPrefix opens every request id a journey's step sends under.
const journeyRequestPrefix = "journey-"

// journeyRequestID is the request a run's step sends its email under: the run
// and the step, so each step of each run is one message, whatever becomes of
// its attempts. The run's id is taken bare.
func journeyRequestID(enrollmentID, stepID string) string {
	return journeyRequestPrefix + bare(enrollmentID) + "-" + stepID
}
