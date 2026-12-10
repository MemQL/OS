package response_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/MemQL/OS/interface/response"
)

func TestOperatorCanFindThePrivateDiagnosisByThePublicReference(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	reply := response.Call(t.Context(), logger, func(ctx context.Context) (int, error) {
		response.Logger(ctx).WarnContext(ctx, "read failed", "reason", "source deadline")
		return 0, errors.New("unfiltered external diagnostic")
	})
	public, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Error struct {
			ID string `json:"error_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(public, &body); err != nil || body.Error.ID == "" || bytes.Contains(public, []byte("source deadline")) {
		t.Fatalf("public reply %s, error %v", public, err)
	}
	events := json.NewDecoder(&logs)
	for _, message := range []string{"read failed", "interface operation failed"} {
		var record map[string]any
		if err := events.Decode(&record); err != nil {
			t.Fatal(err)
		}
		if record["error_id"] != body.Error.ID || record["msg"] != message {
			t.Fatalf("uncorrelated log event: %v", record)
		}
		if message == "read failed" && record["reason"] != "source deadline" {
			t.Fatal("diagnostic missing from the private record")
		}
	}
}

func TestNilPanicStillGetsAReference(t *testing.T) {
	t.Setenv("GODEBUG", "panicnil=1")
	var logs bytes.Buffer
	reply := response.Call(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)), func(context.Context) (int, error) {
		panic(nil)
	})
	if !reply.Failed() || !bytes.Contains(logs.Bytes(), []byte(`"failure_kind":"panic"`)) {
		t.Fatalf("missing failure receipt after panic: %s", &logs)
	}
}
