package decisions

import "testing"

func TestDecisionLog(t *testing.T) {
	for _, c := range []struct {
		log     []string
		state   string
		actions int
	}{
		{nil, "Submitted", 2}, {[]string{"approve"}, "Approved", 1}, {[]string{"reject"}, "Rejected", 0}, {[]string{"approve", "revoke"}, "Revoked", 0}, {[]string{"revoke"}, "", 0}, {[]string{"reject", "approve"}, "", 0}, {[]string{"approve", "reject"}, "", 0},
	} {
		state, actions := Fold(c.log)
		if state != c.state || len(actions) != c.actions {
			t.Errorf("unexpected state for %v", c.log)
		}
	}
}
