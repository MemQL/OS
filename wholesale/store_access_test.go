package wholesale

// store_access_test.go -- the instance and the worker that changes the store, each
// with its own side of the private directory: the tag follows the decision, and
// only for a buyer who proved the address.

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/accessworker"
	"github.com/MemQL/OS/internal/accessworker/fakeshop"
	"github.com/MemQL/OS/wholesale/access"
	"github.com/MemQL/OS/wholesale/decisions"
	"github.com/MemQL/OS/wholesale/program"
)

const theShop = "sample.myshopify.com"

type storefront struct {
	*desk
	shopify *fakeshop.Shop
	worker  accessworker.Settings
}

func newStorefront(t *testing.T) *storefront {
	t.Helper()
	s := &storefront{desk: newDesk(t), shopify: fakeshop.New(theShop)}
	pin, ok := access.ParsePin(bareID(theAccount) + "/" + theStore + "/" + theShop)
	if !ok {
		t.Fatal("the pin")
	}
	dir := t.TempDir()
	s.worker = accessworker.Settings{Credentials: filepath.Join(dir, "pair"), Dir: filepath.Join(dir, "access"), Pin: pin, Now: func() time.Time { return s.now }}
	if err := os.WriteFile(s.worker.Credentials, []byte(`{"client_id":"fixture-app","client_secret":"`+fakeshop.Secret+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEMQL_WHOLESALE_ACCESS_DIR", s.worker.Dir)
	t.Setenv("MEMQL_WHOLESALE_STORE", pin.String())
	return s
}

// applicant is somebody at an address who applied, and accepted the terms through
// the link in the email to it when proven.
func (s *storefront) applicant(id, address string, proven bool) {
	s.t.Helper()
	s.applies(theStore, id)
	s.apps[len(s.apps)-1]["applicantEmail"] = address
	if proven {
		row, err := s.review(id).Accept(program.Assent{SignedName: "Ada Example", Statement: DefaultStatement, LinkIssued: stamp(s.now)}, s.now)
		if err != nil {
			s.t.Fatal(err)
		}
		s.keepEvent(row)
	}
}

// goes runs the instance's pass, the worker's and the instance's again, and wants
// these addresses tagged in the store then.
func (s *storefront) goes(when string, tagged ...string) {
	s.t.Helper()
	s.synced(when)
	if _, err := s.worker.Pass(context.Background(), s.shopify); err != nil {
		s.t.Fatalf("%s: the worker: %v", when, err)
	}
	s.synced(when)
	if got := s.shopify.Tagged(access.Tag); !slices.Equal(got, append([]string{}, tagged...)) {
		s.t.Fatalf("%s: tagged are %v, want %v", when, got, tagged)
	}
}

func (s *storefront) synced(when string) map[string]any {
	s.t.Helper()
	s.now = s.now.Add(time.Minute)
	nodes, err := s.p.syncAccess(asTheSchedule(), nil, 0)
	if err != nil {
		s.t.Fatalf("%s: %v", when, err)
	}
	_, answer := receiptOf(s.t)(nodes, nil)
	return answer
}

// logIs wants an application's whole decision log.
func (s *storefront) logIs(when, app string, want ...string) (last map[string]any) {
	s.t.Helper()
	var got []string
	for _, row := range s.decisions {
		if row["applicationId"] == app {
			got, last = append(got, row["transition"].(string)), row
		}
	}
	if !slices.Equal(got, want) {
		s.t.Fatalf("%s: the log of %s is %v, want %v", when, app, got, want)
	}
	return last
}

func TestTheTagFollowsTheDecision(t *testing.T) {
	s := newStorefront(t)
	s.applicant("app-1", "ada@example.test", true)
	s.goes("before a decision")
	if len(s.shopify.Requests) != 0 {
		t.Fatalf("the store was asked %v", s.shopify.Requests)
	}
	s.decides("app-1", "approve")
	s.goes("after the approval", "ada@example.test")
	row := s.logIs("after the approval", "app-1", "approve", "grantVerified")
	if row["decidedBy"] != decisions.Worker || row["customerRef"] != "gid://shopify/Customer/1001" || row["reason"] != "" {
		t.Fatalf("the entry is %v", row)
	}
	asked := len(s.shopify.Requests)
	s.goes("with nothing more to do", "ada@example.test")
	if len(s.shopify.Requests) != asked {
		t.Fatalf("the store was asked %v again", s.shopify.Requests[asked:])
	}
	// The customer that got it loses it, by whatever address it goes now.
	s.shopify.Customers["gid://shopify/Customer/1001"].Email = "new@example.test"
	s.decides("app-1", "revoke")
	s.goes("after the removal")
	s.logIs("after the removal", "app-1", "approve", "grantVerified", "revoke", "removalVerified")
}

// Whoever typed somebody else's address gets them nothing, and what a person set up
// by hand stays theirs.
func TestTheWorkerIsGivenOnlyWhatIsProven(t *testing.T) {
	s := newStorefront(t)
	s.shopify.Add("other@example.test", true)
	s.shopify.Add("hand@example.test", true, access.Tag)
	s.shopify.Add("squatted@example.test", false)
	s.applicant("typed", "other@example.test", false)
	s.applicant("hand", "hand@example.test", true)
	s.applicant("squatted", "squatted@example.test", true)
	s.decides("typed", "approve")
	s.decides("hand", "approve", "grantVerified", "revoke")
	s.decides("squatted", "approve")
	s.goes("the approvals", "hand@example.test")
	s.logIs("an address nobody proved", "typed", "approve")
	s.logIs("access a person gave", "hand", "approve", "grantVerified", "revoke")
	if row := s.logIs("an account nobody proved", "squatted", "approve", "grantFailed"); row["reason"] != access.FaultUnverified {
		t.Fatalf("the entry is %v", row)
	}
	if !strings.Contains(s.log.String(), AccessFailedLine) || strings.Contains(s.log.String(), "@example.test") {
		t.Fatalf("the lines are %s", s.log)
	}
	// Once the customer has proven it, a person has the check done again.
	for _, c := range s.shopify.Customers {
		c.Verified = true
	}
	s.decides("squatted", "grantRetry")
	s.goes("the account proven", "hand@example.test", "squatted@example.test")
	s.logIs("the account proven", "squatted", "approve", "grantFailed", "grantRetry", "grantVerified")
}

// One address is one customer. A buyer who was removed and approved again by
// another application ends up with access.
func TestARemovalComesBeforeTheNextApproval(t *testing.T) {
	s := newStorefront(t)
	s.applicant("app-1", "ada@example.test", true)
	s.decides("app-1", "approve")
	s.goes("the first", "ada@example.test")
	s.decides("app-1", "revoke")
	s.applicant("app-2", "Ada@example.test", true)
	s.decides("app-2", "approve")
	s.goes("the removal")
	s.logIs("the removal", "app-2", "approve")
	s.goes("the second", "ada@example.test")
	s.logIs("the second", "app-1", "approve", "grantVerified", "revoke", "removalVerified")
	s.logIs("the second", "app-2", "approve", "grantVerified")
}

// A decision made while the worker was at it wins, and the store follows.
func TestADecisionMeanwhileWins(t *testing.T) {
	s := newStorefront(t)
	s.applicant("app-1", "ada@example.test", true)
	s.decides("app-1", "approve")
	s.synced("the approval")
	if _, err := s.worker.Pass(context.Background(), s.shopify); err != nil {
		t.Fatal(err)
	}
	s.decides("app-1", "revoke")
	s.goes("the removal")
	s.logIs("the removal", "app-1", "approve", "revoke", "removalVerified")

	// A result that is not the worker's to give is not recorded.
	s.applicant("app-2", "two@example.test", true)
	s.decides("app-2", "approve")
	for _, forged := range []access.Result{{Customer: ""}, {Customer: "gid://shopify/Order/1"}, {Customer: "gid://shopify/Customer/1", Fault: "made_up"}} {
		forged.Position, forged.Change = "app-2-2", access.Grant
		if err := access.SaveDone(s.worker.Dir, access.Done{Pin: s.worker.Pin.String(), Results: []access.Result{forged}}); err != nil {
			t.Fatal(err)
		}
		s.synced("a forged result")
		s.logIs("a forged result", "app-2", "approve")
	}
}

func TestTheAccessPassIsTheSchedulesForOneStore(t *testing.T) {
	s := newStorefront(t)
	s.applicant("app-1", "ada@example.test", true)
	s.decides("app-1", "approve")
	for name, ctx := range map[string]context.Context{"a person": asTheOwner(), "an operator": asAnOperator()} {
		if _, err := s.p.syncAccess(ctx, nil, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s ran the pass: %v", name, err)
		}
	}
	for _, pin := range []string{"", "other/" + theStore + "/" + theShop, bareID(theAccount) + "/" + theStore + "/another.myshopify.com"} {
		t.Setenv("MEMQL_WHOLESALE_STORE", pin)
		if _, err := s.p.syncAccess(asTheSchedule(), nil, 0); err == nil {
			t.Errorf("the pass ran for %q", pin)
		}
	}
	if _, err := os.Stat(filepath.Join(s.worker.Dir, "work.json")); err == nil {
		t.Error("a list was written")
	}
	// With no worker, every check stays with a person.
	t.Setenv("MEMQL_WHOLESALE_ACCESS_DIR", "")
	if got := s.synced("with no worker"); !maps.Equal(got, map[string]any{"recorded": 0.0, "waiting": 0.0}) {
		t.Fatalf("it answered %v", got)
	}
}

// A check the worker has not finished in an hour says so in the instance's log,
// which also tells of a worker that is stopped or set up wrong.
func TestACheckTheWorkerNeverFinishesLeavesALine(t *testing.T) {
	s := newStorefront(t)
	s.applicant("app-1", "ada@example.test", true)
	s.decides("app-1", "approve")
	s.synced("at once")
	if strings.Contains(s.log.String(), AccessStuckLine) {
		t.Fatal("a check a minute old is called stuck")
	}
	s.now = s.now.Add(time.Hour)
	s.synced("an hour on")
	if !strings.Contains(s.log.String(), AccessStuckLine) {
		t.Errorf("nobody is told: %s", s.log)
	}
}

// One customer may have two applications, under an old address and a new one.
// Removing the old one leaves the tag the newer one stands on.
func TestRemovingAnOldApplicationKeepsTheNewerOnesTag(t *testing.T) {
	s := newStorefront(t)
	s.applicant("app-1", "ada@example.test", true)
	s.decides("app-1", "approve")
	s.goes("the first", "ada@example.test")
	s.shopify.Customers["gid://shopify/Customer/1001"].Email = "new@example.test"
	s.applicant("app-2", "new@example.test", true)
	s.decides("app-2", "approve")
	s.goes("the second", "new@example.test")
	s.decides("app-1", "revoke")
	s.goes("the old one removed", "new@example.test")
	s.logIs("the old one removed", "app-1", "approve", "grantVerified", "revoke")
	s.logIs("the new one stands", "app-2", "approve", "grantVerified")
	s.decides("app-2", "revoke")
	s.goes("both removed")
}
