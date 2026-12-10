package response_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"regexp"
	"testing"

	"github.com/MemQL/OS/interface/cache"
	"github.com/MemQL/OS/interface/events"
	"github.com/MemQL/OS/interface/loading"
	"github.com/MemQL/OS/interface/pagination"
	"github.com/MemQL/OS/interface/response"
)

type snapshotFailure struct{ Detail string }

func (err *snapshotFailure) Error() string { return err.Detail }

func TestCallRejectsNestedFailedReadSnapshots(t *testing.T) {
	const saved = "retained private record"
	cause := &snapshotFailure{Detail: "private read failure"}
	load := loading.Snapshot[string, string]{Key: "private key", Value: saved, HasValue: true, Err: cause}
	cached := cache.Snapshot[string]{Value: saved, HasValue: true, Err: cause}
	live := events.Snapshot[string]{Value: saved, HasValue: true, Err: cause}
	pages := pagination.Snapshot[string]{Rows: []string{saved}, Err: cause}

	for _, tc := range []struct {
		name     string
		snapshot any
	}{
		{"loading", load}, {"cache", cached}, {"events", live}, {"pagination", pages},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			reply := response.Call(t.Context(), logger, func(context.Context) (map[string]any, error) {
				return map[string]any{"partial": "unreleased sibling result", "reads": []any{tc.snapshot}}, nil
			})
			if !reply.Failed() {
				t.Fatal("response admitted a failed snapshot nested in an otherwise successful operation")
			}
			var entry map[string]any
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
				t.Fatalf("missing server log record: %v", err)
			}
			id, _ := entry["error_id"].(string)
			if !regexp.MustCompile(`^ERR-[0-9a-f]{32}$`).MatchString(id) {
				t.Fatalf("server logged invalid reference %q", id)
			}
			raw, err := json.Marshal(reply)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"error": map[string]any{
				"message":  "Something went wrong. Contact an administrator with this reference.",
				"error_id": id,
			}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("public response contained more than the safe message and server reference: %s", raw)
			}
		})
	}
	if load.Err != cause || cached.Err != cause || live.Err != cause || pages.Err != cause {
		t.Error("public conversion discarded an internal error")
	}
	if load.Value != saved || cached.Value != saved || live.Value != saved || !reflect.DeepEqual(pages.Rows, []string{saved}) {
		t.Error("public conversion discarded a locally retained value")
	}
}

func TestSuccessfulSnapshotsCanPublishTheSelectedValue(t *testing.T) {
	for name, snapshot := range map[string]any{
		"loading":    loading.Snapshot[string, int]{Value: 3, HasValue: true},
		"cache":      cache.Snapshot[int]{Value: 3, HasValue: true, Changed: make(chan struct{})},
		"events":     events.Snapshot[int]{Value: 3, HasValue: true},
		"pagination": pagination.Snapshot[int]{Rows: []int{3}},
	} {
		t.Run(name, func(t *testing.T) {
			reply := response.Call(t.Context(), nil, func(context.Context) (any, error) { return snapshot, nil })
			raw, err := json.Marshal(reply)
			if err != nil || reply.Failed() || bytes.Contains(raw, []byte("Changed")) {
				t.Fatalf("unexpected response for a successful read: %s, %v", raw, err)
			}
			var got struct {
				Value struct {
					Value int
					Rows  []int
				}
			}
			if err := json.Unmarshal(raw, &got); err != nil || (got.Value.Value != 3 && !reflect.DeepEqual(got.Value.Rows, []int{3})) {
				t.Fatalf("missing selected result: %s, %v", raw, err)
			}
		})
	}
}
