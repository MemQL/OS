package deploycmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// MovedPerson is one line of an email-move file: one mailbox as the other instance held it.
type MovedPerson struct {
	Email          string            `json:"email"`
	Status         string            `json:"status"`
	JoinedAt       string            `json:"joinedAt"`
	ConfirmedAt    string            `json:"confirmedAt"`
	UnsubscribedAt string            `json:"unsubscribedAt"`
	Signup         *MovedSignup      `json:"signup"`
	Consent        []MovedConsent    `json:"consent"`
	Suppression    *MovedSuppression `json:"suppression"`
	Runs           []MovedRun        `json:"runs"`
}

// MovedSignup is the sign-up the person made there: the sentence and the
// revision they agreed to, when, and its status.
type MovedSignup struct {
	ConsentText     string `json:"consentText"`
	ConsentRevision string `json:"consentRevision"`
	RequestedAt     string `json:"requestedAt"`
	Status          string `json:"status"`
}

// MovedConsent is one of the person's consent events there.
type MovedConsent struct {
	Kind       string `json:"kind"`
	OccurredAt string `json:"occurredAt"`
}

// MovedSuppression is the person's opt-out there.
type MovedSuppression struct {
	Reason string `json:"reason"`
	At     string `json:"at"`
}

// MovedRun is one of the person's runs there, its journey named by the slug
// email-apply names it by. InDoubt must be there: a run whose step's email may
// have gone is never moved as one still to send.
type MovedRun struct {
	Journey     string `json:"journey"`
	StepID      string `json:"stepId"`
	StepIndex   int    `json:"stepIndex"`
	Status      string `json:"status"`
	NextAt      string `json:"nextAt"`
	ExitReason  string `json:"exitReason"`
	EnrolledAt  string `json:"enrolledAt"`
	TriggeredAt string `json:"triggeredAt"`
	CompletedAt string `json:"completedAt"`
	Attempts    int    `json:"attempts"`
	InDoubt     *bool  `json:"inDoubt"`
}

// movedJourney is how a record names a run's journey: by its slug.
var movedJourney = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// What campaignMovePerson answers for one person: one of the outcomes, and
// the counts.
var (
	moveOutcomes = []string{"moved", "completed", "unchanged", "present"}
	moveCounts   = []string{"recipients", "signups", "consents", "suppressions", "runs", "open", "inDoubt", "optOuts", "differs"}
)

// EmailMove moves the people of another instance's newsletter into the
// newsletter of site, as that instance held them, from people, an email-move
// file. It reads the whole file before it sends anything, and refuses the
// first record it cannot move by its number and the name of a field, never a
// value. Then it calls campaignMovePerson once for each record, in order, with
// each run's journey named by the id email-apply gave its slug in account, and
// stops at the first refusal, naming the record. It answers counts alone: the
// people, the outcomes, the rows written or, with dryRun, that would be, the
// runs among them still open and in doubt, the opt-outs moved onto people
// already here, and the people whose status here differs from the file's.
// Moving the same file again writes only what is missing. Somebody who may not see who
// gets the emails is answered no counts, only how many people were taken.
func EmailMove(ctx context.Context, c Call, account, site string, people []byte, dryRun bool) (map[string]any, error) {
	account, site = bareIn(accountType, account), bareIn(siteType, site)
	if account == "" {
		return nil, errors.New("expected an account ID")
	}
	if site == "" {
		return nil, errors.New("expected a site ID")
	}
	moving, err := readMovedPeople(people)
	if err != nil {
		return nil, err
	}
	n := map[string]int{}
	for i, p := range moving {
		row, err := single(ctx, c, "builtin campaignMovePerson", map[string]any{"siteId": site, "person": p.asSent(account), "dryRun": dryRun})
		if err == nil {
			err = countMove(n, row)
		}
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", i+1, err)
		}
	}
	if n["taken"] > 0 {
		return map[string]any{"people": len(moving), "taken": n["taken"], "dryRun": dryRun}, nil
	}
	return map[string]any{
		"people": len(moving), "moved": n["moved"], "completed": n["completed"], "unchanged": n["unchanged"], "present": n["present"],
		"optOuts": n["optOuts"], "differs": n["differs"],
		"rows": map[string]any{"recipients": n["recipients"], "signups": n["signups"], "consents": n["consents"], "suppressions": n["suppressions"], "runs": n["runs"]},
		"open": n["open"], "inDoubt": n["inDoubt"], "dryRun": dryRun,
	}, nil
}

// readMovedPeople reads every record of an email-move file, numbered from 1.
// The decoder's own words can quote the file, so a record that does not read
// is refused by its number, and by the field a type error names.
func readMovedPeople(file []byte) ([]MovedPerson, error) {
	d := json.NewDecoder(bytes.NewReader(file))
	d.DisallowUnknownFields()
	var people []MovedPerson
	first := map[string]int{} // the record each mailbox is first in
	for n := 1; ; n++ {
		var p MovedPerson
		err := d.Decode(&p)
		var typed *json.UnmarshalTypeError
		switch {
		case err == io.EOF:
			return people, nil
		case errors.As(err, &typed) && typed.Field != "":
			return nil, fmt.Errorf("record %d: %s does not read", n, typed.Field)
		case err != nil:
			return nil, fmt.Errorf("record %d does not read as a person", n)
		}
		for i, run := range p.Runs {
			if run.InDoubt == nil {
				return nil, fmt.Errorf("record %d: runs[%d].inDoubt does not read", n, i)
			}
		}
		mailbox := strings.ToLower(strings.TrimSpace(p.Email))
		if mailbox == "" {
			return nil, fmt.Errorf("record %d has no address", n)
		}
		if m, seen := first[mailbox]; seen {
			return nil, fmt.Errorf("records %d and %d are one mailbox", m, n)
		}
		first[mailbox] = n
		for i, run := range p.Runs {
			if !movedJourney.MatchString(run.Journey) {
				return nil, fmt.Errorf("record %d: runs[%d].journey names no automation", n, i)
			}
		}
		people = append(people, p)
	}
}

// asSent is the person as campaignMovePerson takes them: the record, each run
// naming its journey by the id email-apply gave the slug in account, and
// nothing null or empty, which the builtin reads as absent and which the
// instance's language need not take.
func (p MovedPerson) asSent(account string) map[string]any {
	data, _ := json.Marshal(p) // a record's fields always encode
	var person map[string]any
	_ = json.Unmarshal(data, &person)
	for key, value := range person {
		if list, isList := value.([]any); value == nil || isList && len(list) == 0 {
			delete(person, key)
		}
	}
	runs, _ := person["runs"].([]any)
	for i, run := range runs {
		sent := run.(map[string]any)
		delete(sent, "journey")
		sent["journeyId"] = stableID(account, "journey", p.Runs[i].Journey)
	}
	return person
}

// countMove adds one person's answer to n: its outcome, and each count.
func countMove(n map[string]int, row map[string]any) error {
	outcome := col(row, "outcome")
	if outcome == "taken" {
		n[outcome]++
		return nil
	}
	if !slices.Contains(moveOutcomes, outcome) {
		return errors.New("the instance answered no outcome")
	}
	n[outcome]++
	for _, key := range moveCounts {
		count, err := number(row, key)
		if err != nil {
			return err
		}
		n[key] += count
	}
	return nil
}
