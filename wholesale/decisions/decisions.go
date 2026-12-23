// Package decisions defines the transitions shared by the app and its generated actions.
package decisions

import (
	"errors"
	"slices"
	"strconv"
)

const Part = "app:deployables/wholesale"
const Concept = "v1:wholesale:applicationDecision"

// Worker is who decidedBy names for a check that a worker did in the store.
const Worker = "system:wholesale:access"

func Key(application string, index int) string { return application + "-" + strconv.Itoa(index+1) }

// An approval never implies access. Even a revocation before the first
// verification needs a check for access granted outside the app.
type Status struct {
	Decision, Access, Queue string
	Actions                 []string
}

func (s Status) next(event string) Status {
	if !slices.Contains(s.Actions, event) {
		return Status{}
	}
	switch event {
	case "reject":
		return Status{Decision: "Rejected"}
	case "approve", "grantRetry":
		return Status{"Approved", "Check access in the store", "accessPending", []string{"revoke", "grantVerified", "grantFailed"}}
	case "grantFailed":
		return Status{"Approved", "Access setup failed", "accessFailed", []string{"revoke", "grantVerified", "grantRetry"}}
	case "grantVerified":
		return Status{Decision: "Approved", Access: "Access verified in the store", Actions: []string{"revoke"}}
	case "revoke", "removalRetry":
		return Status{"Revoked", "Check that access is absent", "accessPending", []string{"removalVerified", "removalFailed"}}
	case "removalFailed":
		return Status{"Revoked", "Access removal failed", "accessFailed", []string{"removalVerified", "removalRetry"}}
	case "removalVerified":
		return Status{Decision: "Revoked", Access: "Verified no access in the store"}
	}
	return Status{}
}

// Fold retains the original decision-only contract. Access checks
// have their own actions, including after a terminal revocation.
func Fold(events []string) (string, []string) {
	state := Assess(events)
	var actions []string
	for _, action := range state.Actions {
		if isDecision(action) {
			actions = append(actions, action)
		}
	}
	return state.Decision, actions
}

func isDecision(action string) bool {
	return action == "approve" || action == "reject" || action == "revoke"
}

func Assess(events []string) Status {
	s := Status{Decision: "Submitted", Actions: []string{"approve", "reject"}}
	for _, event := range events {
		s = s.next(event)
	}
	return s
}

// Retry can return to an earlier state. Bind the change to its exact
// position even if the state still permits the same action. Preserve direct
// decision calls from before fulfillment existed.
func Allows(application string, events []string, action, expected string) bool {
	legacy := expected == "" && isDecision(action)
	return (legacy || expected == Key(application, len(events))) && slices.Contains(Assess(events).Actions, action)
}

func Read(application, site, store, account string, get func(string) (map[string]any, error)) ([]string, []string, error) {
	var events, dates []string
	for i := 0; ; i++ {
		id := Key(application, i)
		row, err := get(id)
		if err != nil {
			return nil, nil, err
		}
		if row == nil {
			break
		}
		event, ok := validEvent(row, id, application, site, store, account)
		if !ok {
			return nil, nil, errors.New("invalid decision scope")
		}
		events = append(events, event)
		dates = append(dates, row["decidedAt"].(string))
	}
	if Assess(events).Decision == "" {
		return nil, nil, errors.New("invalid decision history")
	}
	return events, dates, nil
}

func validEvent(row map[string]any, id, application, site, store, account string) (string, bool) {
	event, _ := row["transition"].(string)
	at, _ := row["decidedAt"].(string)
	return event, row["id"] == Concept+":"+id && row["applicationId"] == application && row["siteId"] == site && row["storeId"] == store && row["accountId"] == account && event != "" && at != ""
}

// Page reads one position at a time for all applications still in play.
// Each query asks only for the exact keys of one authorized page. A missing
// position ends a history, as for a single application.
func Page(ids []string, site, store, account string, read func([]string) ([]map[string]any, error)) (map[string]Status, error) {
	invalid := errors.New("invalid decision page")
	if len(ids) > 50 {
		return nil, invalid
	}
	status := map[string]Status{}
	for _, id := range ids {
		if id == "" || status[id].Decision != "" {
			return nil, invalid
		}
		status[id] = Assess(nil)
	}
	active := ids
	for i := 0; len(active) > 0; i++ {
		keys := make([]string, 0, len(active))
		requested := map[string]bool{}
		for _, id := range active {
			keys = append(keys, Concept+":"+Key(id, i))
			requested[id] = true
		}
		rows, err := read(keys)
		if err != nil {
			return nil, err
		}
		active = nil
		for _, row := range rows {
			id, _ := row["applicationId"].(string)
			event, ok := validEvent(row, Key(id, i), id, site, store, account)
			if !ok || !requested[id] {
				return nil, invalid
			}
			delete(requested, id)
			next := status[id].next(event)
			if next.Decision == "" {
				return nil, invalid
			}
			status[id] = next
			if len(next.Actions) > 0 {
				active = append(active, id)
			}
		}
	}
	return status, nil
}
