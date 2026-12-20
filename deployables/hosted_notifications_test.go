package deployables

import (
	"encoding/json"
	"errors"
	"github.com/MemQL/OS/pipelines"
	"strings"
	"testing"
)

func TestGeneratedNotificationReview(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	site := map[string]any{"id": "v1:deployables:site:demo", "createdAt": "2026-01-03T10:00:00Z"}
	review := pipelines.NotificationReview{Fence: "private-binding", Mode: "issues"}
	review.Inbox[0] = pipelines.HostedNotice{Version: 13, Attempt: 2, Steps: 3, Completed: 1, State: "cleanup", Unread: true}
	page := func(err error) *operationPage {
		v := &operationPage{changes: map[string]operation{}}
		v.Section = "tracking"
		v.pipelineNotifications(site, review, err)
		for key, cmd := range v.changes {
			if changeEffects[key] == "" || !reviewedSectionAction(v, "", key, cmd) || reviewedSectionAction(v, "other", key, cmd) {
				t.Errorf("notification action missing or unscoped: %s", key)
			}
		}
		raw, _ := json.Marshal(v)
		if strings.Contains(string(raw), "private-") {
			t.Fatal("private notification evidence escaped")
		}
		return v
	}
	v := page(nil)
	for _, op := range []string{"notifyAll", "notifyOff", "notifyRead"} {
		if _, ok := v.changes[op]; !ok {
			t.Fatal("missing action", op)
		}
	}
	if len(v.Records) != 3 || len(v.Facts) < 2 {
		t.Fatal("missing inbox or unconfigured channel offered")
	}
	if failed := page(errors.New("private-provider")); len(failed.Records) != 0 {
		t.Fatal("actions despite missing inbox")
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	if read := page(nil); len(read.Records) != 0 || len(read.Facts) < 2 {
		t.Fatal("read-only inbox")
	}
}
