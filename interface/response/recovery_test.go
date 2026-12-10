package response_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/cache"
	"github.com/MemQL/OS/interface/response"
)

func TestCacheRetryPublishesOnlyAfterSuccessfulRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type answer struct {
			value string
			err   error
		}
		answers := make(chan answer, 1)
		reads := cache.New(func(ctx context.Context, key string) (string, error) {
			select {
			case next := <-answers:
				return next.value, next.err
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})
		defer reads.Close()
		const key = "records"
		defer reads.Retain(key)()
		var log bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&log, nil))
		public := func() []byte {
			t.Helper()
			synctest.Wait()
			log.Reset()
			reply := response.Call(t.Context(), logger, func(context.Context) (cache.Snapshot[string], error) {
				return reads.Snapshot(key), nil
			})
			wire, err := json.Marshal(reply)
			if err != nil {
				t.Fatal(err)
			}
			return wire
		}
		checkValue := func(want string) {
			t.Helper()
			var got struct{ Value cache.Snapshot[string] }
			if err := json.Unmarshal(public(), &got); err != nil || !got.Value.HasValue || got.Value.Value != want || log.Len() != 0 {
				t.Fatalf("public value = %+v, want %q, decode error = %v", got, want, err)
			}
		}
		checkWithheld := func() {
			t.Helper()
			wire := public()
			var event struct {
				ID string `json:"error_id"`
			}
			if err := json.Unmarshal(log.Bytes(), &event); err != nil || event.ID == "" {
				t.Fatalf("expected a failure with an operator reference; public reply = %s", wire)
			}
			var got map[string]any
			want := map[string]any{"error": map[string]any{
				"message": "Something went wrong. Contact an administrator with this reference.", "error_id": event.ID,
			}}
			if err := json.Unmarshal(wire, &got); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("unexpected public failure: %s", wire)
			}
		}

		answers <- answer{value: "previous selection"}
		checkValue("previous selection")
		reads.Invalidate(key)
		answers <- answer{err: errors.New("read refused")}
		checkWithheld()
		reads.Invalidate(key)
		if s := reads.Snapshot(key); !s.Loading || !s.HasValue || s.Value != "previous selection" || s.Err != nil {
			t.Fatalf("internal retry state = %+v", s)
		}
		checkWithheld()
		answers <- answer{value: "current selection"}
		checkValue("current selection")
	})
}
