package fleet

import (
	"regexp"
	"strconv"
	"strings"
)

// These are releases of the program. They never grant a capability or change
// the protocol, which the worker advertises independently.
type cockpitRow struct {
	Running string `json:"running"`
	Latest  string `json:"latest"`
	Update  bool   `json:"update,omitempty"`
}

// Only stable numeric releases are published. Keep unchecked machine input
// out of the page, and compare components numerically (2.10 follows 2.9).
var stableCockpit = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})[.](0|[1-9][0-9]{0,8})[.](0|[1-9][0-9]{0,8})$`)

func runningCockpit(headers []string, ad advertisement) string {
	if len(headers) == 1 && stableCockpit.MatchString(headers[0]) {
		return headers[0]
	}
	// The original Cockpit reports its abilities and version 1. An ordinary
	// CLI worker can speak the same protocol, but does not send abilities.
	if len(headers) == 0 && ad.Can != nil && ad.Version == "1" {
		return "1"
	}
	return ""
}

func cockpitStatus(running, latest string) *cockpitRow {
	if !stableCockpit.MatchString(latest) {
		return nil
	}
	from := running
	if from == "1" {
		from = "1.0.0"
	}
	if !stableCockpit.MatchString(from) {
		return nil
	}
	row := &cockpitRow{Running: running, Latest: latest}
	next := strings.Split(latest, ".")
	for i, part := range strings.Split(from, ".") {
		a, _ := strconv.Atoi(part)
		b, _ := strconv.Atoi(next[i])
		if a != b {
			row.Update = a < b
			break
		}
	}
	return row
}
