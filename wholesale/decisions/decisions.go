// Package decisions defines the transitions shared by the app and its generated actions.
package decisions

import (
	"errors"
	"strconv"
)

const Part = "app:deployables/wholesale"
const Concept = "v1:wholesale:applicationDecision"

func Key(application string, index int) string { return application + "-" + strconv.Itoa(index+1) }

func Fold(events []string) (string, []string) {
	switch len(events) {
	case 0:
		return "Submitted", []string{"approve", "reject"}
	case 1:
		switch events[0] {
		case "approve":
			return "Approved", []string{"revoke"}
		case "reject":
			return "Rejected", nil
		}
	case 2:
		if events[0] == "approve" && events[1] == "revoke" {
			return "Revoked", nil
		}
	}
	return "", nil
}

func Read(application, site, store, account string, get func(string) (map[string]any, error)) ([]string, []string, error) {
	var events, dates []string
	for i := 0; i < 2; i++ {
		id := Key(application, i)
		row, err := get(id)
		if err != nil {
			return nil, nil, err
		}
		if row == nil {
			break
		}
		event, _ := row["transition"].(string)
		at, _ := row["decidedAt"].(string)
		if row["id"] != Concept+":"+id || row["applicationId"] != application || row["siteId"] != site || row["storeId"] != store || row["accountId"] != account || event == "" || at == "" {
			return nil, nil, errors.New("invalid decision scope")
		}
		events = append(events, event)
		dates = append(dates, at)
	}
	if state, _ := Fold(events); state == "" {
		return nil, nil, errors.New("invalid decision history")
	}
	return events, dates, nil
}
