package deploycmd

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// TestOrganizationNameChangesTheNameAlone: the instance is sent the account and
// the trimmed name, nothing else, and the answer is the name read back.
func TestOrganizationNameChangesTheNameAlone(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{
		"mutation updateClientAccount": {{"id": "v1:accounts:account:self"}},
		"query clientAccountById":      {{"id": "v1:accounts:account:self", "name": "Example"}},
	}, &seen)
	out, err := OrganizationName(context.Background(), call, "self", " Example ")
	if err != nil || !reflect.DeepEqual(out, map[string]any{"accountId": "self", "name": "Example"}) {
		t.Fatalf("answered %v (%v)", out, err)
	}
	want := []recorded{
		{"mutation updateClientAccount", map[string]any{"accountId": "v1:accounts:account:self", "name": "Example"}},
		{"query clientAccountById", map[string]any{"accountId": "v1:accounts:account:self"}},
	}
	if !reflect.DeepEqual(seen, want) {
		t.Errorf("sent %v, want %v", seen, want)
	}
}

// TestOrganizationNameRefusesWhatIsNoName: a name people read in an email is
// one line of 1 to 200 characters; anything else is refused before a call.
func TestOrganizationNameRefusesWhatIsNoName(t *testing.T) {
	for _, tc := range []struct{ account, name string }{
		{"", "Example"}, {"a:b", "Example"}, {"self", ""}, {"self", "  "}, {"self", "two\nlines"}, {"self", strings.Repeat("é", 201)},
	} {
		var seen []recorded
		if out, err := OrganizationName(context.Background(), fakeCall(nil, &seen), tc.account, tc.name); err == nil || out != nil || len(seen) != 0 {
			t.Errorf("%q %q answered %v (%v) after %v", tc.account, tc.name, out, err, seen)
		}
	}
}

// TestOrganizationNameSaysWhenTheNameDidNotTake: the name read back is another.
func TestOrganizationNameSaysWhenTheNameDidNotTake(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{
		"mutation updateClientAccount": {{"id": "v1:accounts:account:self"}},
		"query clientAccountById":      {{"id": "v1:accounts:account:self", "name": "Before"}},
	}, &seen)
	if out, err := OrganizationName(context.Background(), call, "self", "Example"); err == nil {
		t.Errorf("answered %v, want an error", out)
	}
}
