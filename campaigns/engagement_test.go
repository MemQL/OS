package campaigns

import (
	"context"
	"errors"
	"testing"

	"github.com/MemQL/OS/email"
)

// engagement_test.go -- a tracked newsletter: who asks for it, and what the
// provider's reports of its messages count.

// TestANewsletterIsTrackedOnlyWhenConfirmedSo: nothing is tracked unless it was
// asked for, and what was confirmed untracked never goes out tracked.
func TestANewsletterIsTrackedOnlyWhenConfirmedSo(t *testing.T) {
	for _, tracked := range []bool{false, true} {
		sg := newSendingWorld(t)
		plain, shown := str(sg.ask(""), "confirm"), map[string]any{"track": tracked}
		got, err := sg.asked(shown)
		if err != nil || got["tracked"] != tracked || (str(got, "confirm") == plain) == tracked {
			t.Fatalf("tracked %v, it was shown as %v (%v); untracked its confirm is %s", tracked, got, err, plain)
		}
		if tracked {
			if refused, err := sg.asked(map[string]any{"track": true, "confirm": plain}); err != nil || refused["message"] != newsletterVoid {
				t.Errorf("confirmed untracked and started tracked, it answered %v, %v", refused, err)
			}
		}
		if got, err = sg.asked(map[string]any{"track": tracked, "confirm": got["confirm"]}); err != nil || got["status"] != "active" {
			t.Fatalf("it did not start: %v, %v", got, err)
		}
		sg.passed()
		sent := 0
		for _, c := range sg.m.callsTo("Send") {
			if sent++; c.message.Tracked != tracked {
				t.Errorf("tracked %v, a message went with %v", tracked, c.message.Tracked)
			}
		}
		if sent == 0 {
			t.Error("nothing went")
		}
	}
}

// engagedWorld is a reportWorld whose reported delivery is of the newsletter
// n1.
func engagedWorld(t *testing.T) *reportWorld {
	t.Helper()
	rw := newReportWorld(t)
	rw.e.change("delivery", reportedDelivery, func(row map[string]any) { row["journeyId"] = "n1" })
	return rw
}

func engaged(kind, link string) email.EngagementReport {
	return email.EngagementReport{AccountID: "self", DeliveryID: reportedDelivery, MessageID: "11111111-2222-4333-8444-555555555555", Kind: kind, Link: link}
}

// TestEngagementIsCountedOnceAndNamesNobody: a message opened twice and two
// links of it followed are one open and one click, and the rows hold nothing
// of the person, the message or the link.
func TestEngagementIsCountedOnceAndNamesNobody(t *testing.T) {
	rw := engagedWorld(t)
	for _, r := range []email.EngagementReport{
		engaged(email.EngagementOpened, ""), engaged(email.EngagementOpened, ""),
		engaged(email.EngagementClicked, "https://shop.example.test/new"), engaged(email.EngagementClicked, "https://shop.example.test/sale?a=1"),
	} {
		if err := rw.w.ApplyEngagement(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	kinds := map[any]int{}
	for id, row := range rw.e.rows["newsletterEngagement"] {
		kinds[row["kind"]]++
		for field, value := range row {
			switch field {
			case "id", "ownerUserId", "createdAt", "kind":
			case "accountId":
				if bare(str(row, field)) != "self" {
					t.Errorf("%s is of %v", id, value)
				}
			case "journeyId":
				if value != "n1" {
					t.Errorf("%s is of the newsletter %v", id, value)
				}
			default:
				t.Errorf("a row holds %s", field)
			}
		}
	}
	if len(kinds) != 2 || kinds["opened"] != 1 || kinds["clicked"] != 1 {
		t.Errorf("counted %v, want one opened and one clicked", kinds)
	}
}

func TestEngagementThatIsNotCounted(t *testing.T) {
	automation := newReportWorld(t)
	test := engaged(email.EngagementOpened, "")
	test.DeliveryID = ""
	foreign := engaged(email.EngagementOpened, "")
	foreign.AccountID = "client-b"
	early := engaged(email.EngagementOpened, "")
	early.DeliveryID = "delivery-r2"
	for name, c := range map[string]struct {
		world  *reportWorld
		report email.EngagementReport
		want   error
	}{
		"an automation's email":      {world: automation, report: engaged(email.EngagementOpened, "")},
		"a test's":                   {report: test},
		"the unsubscribe link":       {report: engaged(email.EngagementClicked, "https://shop.example.test"+UnsubscribePath+"?token=x")},
		"the preferences link":       {report: engaged(email.EngagementClicked, "https://shop.example.test"+PreferencesPath+"?token=x")},
		"another organization's":     {report: foreign, want: email.ErrReportUnmatched},
		"a delivery not written yet": {report: early, want: email.ErrDeliveryNotRecorded},
	} {
		if c.world == nil {
			c.world = engagedWorld(t)
		}
		if err := c.world.w.ApplyEngagement(context.Background(), c.report); !errors.Is(err, c.want) {
			t.Errorf("%s answered %v, want %v", name, err, c.want)
		}
		if rows := c.world.e.rows["newsletterEngagement"]; len(rows) != 0 {
			t.Errorf("%s was counted: %v", name, rows)
		}
	}
}
