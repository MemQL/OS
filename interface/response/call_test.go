package response_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/response"
)

func TestCallReturnsSuccessfulValueIncludingZero(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	type contextKey struct{}
	ctx := context.WithValue(t.Context(), contextKey{}, 5)
	for _, value := range []int{0, 7} {
		reply := response.Call(ctx, logger, func(c context.Context) (int, error) {
			if c.Value(contextKey{}) != 5 {
				t.Fatal("operation lost the caller's context value")
			}
			return value, nil
		})
		raw, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil || !reflect.DeepEqual(got, map[string]any{"value": float64(value)}) {
			t.Fatalf("success response = %s, want only value %d", raw, value)
		}
	}
}

type encodedValue func() ([]byte, error)

func (v encodedValue) MarshalJSON() ([]byte, error) { return v() }

func TestCallContainsFailureWhileEncodingAResult(t *testing.T) {
	const secret = "unpublishable encoder diagnosis"
	for _, mode := range []string{"error", "panic"} {
		t.Run(mode, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			reply := response.Call(t.Context(), logger, func(context.Context) (encodedValue, error) {
				return func() ([]byte, error) {
					if mode == "panic" {
						panic(secret)
					}
					return nil, errors.New(secret)
				}, nil
			})
			raw, err := json.Marshal(reply)
			if err != nil {
				t.Fatalf("could not encode public response: %v", err)
			}
			var got map[string]map[string]string
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			id := got["error"]["error_id"]
			if !regexp.MustCompile(`^ERR-[0-9a-f]{32}$`).MatchString(id) ||
				!reflect.DeepEqual(got, map[string]map[string]string{"error": {
					"message": "Something went wrong. Contact an administrator with this reference.", "error_id": id,
				}}) {
				t.Fatalf("unexpected public response: %s", raw)
			}
			var event map[string]any
			if err := json.Unmarshal(logs.Bytes(), &event); err != nil || event["error_id"] != id || strings.Contains(logs.String(), secret) {
				t.Fatalf("unsafe or uncorrelated log entry: %s", &logs)
			}
		})
	}
}

func TestCallNeverEncodesThePartialValueFromAFailedOperation(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	attempts := 0
	reply := response.Call(t.Context(), logger, func(context.Context) (encodedValue, error) {
		return func() ([]byte, error) { attempts++; return []byte(`"private partial value"`), nil }, errors.New("operation failed")
	})
	raw, err := json.Marshal(reply)
	if err != nil || attempts != 0 || !strings.Contains(string(raw), `"error_id"`) || strings.Contains(string(raw), "private partial value") {
		t.Fatalf("partial value encoded %d times, reply=%s err=%v", attempts, raw, err)
	}
}

func TestCallPublishesOnlyAnOpaqueReferenceForErrorsAndPanics(t *testing.T) {
	const (
		inputID = "ERR-ffffffffffffffffffffffffffffffff"
		detail  = "private diagnostic from request " + inputID
		partial = "incomplete private result"
	)
	validID := regexp.MustCompile(`^ERR-[0-9a-f]{32}$`)
	seen := make(map[string]bool)
	for _, kind := range []string{"error", "error", "panic"} {
		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, nil)).With("operation", "read")
		reply := response.Call(t.Context(), logger, func(context.Context) (string, error) {
			if kind == "panic" {
				panic(detail)
			}
			return partial, errors.New(detail)
		})
		raw, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]map[string]string
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("%s response = %s: %v", kind, raw, err)
		}
		id := got["error"]["error_id"]
		if !validID.MatchString(id) || id == inputID || seen[id] {
			t.Fatalf("%s response reused or emitted an invalid reference: %q", kind, id)
		}
		seen[id] = true
		want := map[string]map[string]string{
			"error": {
				"error_id": id,
				"message":  "Something went wrong. Contact an administrator with this reference.",
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s response = %s, want only safe message and reference", kind, raw)
		}
		var event map[string]any
		if err := json.Unmarshal(logs.Bytes(), &event); err != nil {
			t.Fatalf("%s must produce one log record: %v", kind, err)
		}
		if event["error_id"] != id || strings.Count(logs.String(), id) != 1 || event["failure_kind"] != kind || event["operation"] != "read" {
			t.Fatalf("%s log does not correlate with its reply: %s", kind, &logs)
		}
		for _, private := range []string{"private diagnostic", inputID, partial} {
			if strings.Contains(logs.String(), private) {
				t.Errorf("%s log includes private input %q", kind, private)
			}
		}
	}
}

func TestCallUsesServerDefaultLoggerWhenNoneIsSupplied(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	reply := response.Call(t.Context(), nil, func(context.Context) (int, error) {
		return 0, errors.New("private diagnostic")
	})
	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Error struct {
			ID string `json:"error_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if err := json.Unmarshal(logs.Bytes(), &event); err != nil {
		t.Fatalf("default server log: %v", err)
	}
	if id := envelope.Error.ID; id == "" || event["error_id"] != id || event["failure_kind"] != "error" {
		t.Fatalf("default server log does not match client reference: %s", &logs)
	}
}
