package response_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"sync"
	"testing"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/response"
)

func checkRetiredReply(t *testing.T, reply response.Reply, logs *bytes.Buffer) {
	t.Helper()
	// A transport can copy a ready reply and consult it from several callers.
	var copies sync.WaitGroup
	for range 4 {
		copies.Go(func() {
			if !reply.Failed() {
				t.Error("retired read still reports success")
			}
			if _, err := json.Marshal(reply); err != nil {
				t.Error(err)
			}
		})
	}
	copies.Wait()
	wire, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		ID string `json:"error_id"`
	}
	if err := json.Unmarshal(logs.Bytes(), &record); err != nil || record.ID == "" {
		t.Fatalf("wanted one correlated failure record, got %s", logs)
	}
	want := map[string]any{"error": map[string]any{
		"error_id": record.ID, "message": "Something went wrong. Contact an administrator with this reference.",
	}}
	var got map[string]any
	if err := json.Unmarshal(wire, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected public response: %s", wire)
	}
}

func TestScopedReadNeverStartsWithRetiredAccess(t *testing.T) {
	s := access.NewSession("original")
	ctx, release := s.Scope().Bind(t.Context())
	defer release()
	s.SignOut()
	var logs bytes.Buffer
	called := false
	reply := response.Call(ctx, slog.New(slog.NewJSONHandler(&logs, nil)), func(context.Context) (int, error) {
		called = true
		return 1, nil
	})
	if called {
		t.Error("operation ran after sign-out")
	}
	checkRetiredReply(t, reply, &logs)
}

func TestScopedReadIgnoresLateCompletion(t *testing.T) {
	for _, stage := range []string{"reading", "encoding"} {
		t.Run(stage, func(t *testing.T) {
			s := access.NewSession("original")
			ctx, release := s.Scope().Bind(t.Context())
			defer release()
			var logs bytes.Buffer
			entered, resume := make(chan struct{}), make(chan struct{})
			done := make(chan response.Reply, 1)
			encoded := false
			go func() {
				done <- response.Call(ctx, slog.New(slog.NewJSONHandler(&logs, nil)), func(context.Context) (encodedValue, error) {
					if stage == "reading" {
						close(entered)
						<-resume
					}
					return func() ([]byte, error) {
						encoded = true
						if stage == "encoding" {
							close(entered)
							<-resume
						}
						return []byte(`"earlier selection"`), nil
					}, nil
				})
			}()
			<-entered
			if stage == "reading" {
				s.SignOut()
			} else {
				s.SetPermissions("reduced")
			}
			close(resume)
			reply := <-done
			if stage == "reading" && encoded {
				t.Error("the retired result reached the application encoder")
			}
			checkRetiredReply(t, reply, &logs)
		})
	}
}

func TestScopedReadRechecksBufferedReplies(t *testing.T) {
	s := access.NewSession("original")
	ctx, release := s.Scope().Bind(t.Context())
	var logs bytes.Buffer
	reply := response.Call(ctx, slog.New(slog.NewJSONHandler(&logs, nil)), func(context.Context) (string, error) { return "saved", nil })
	release()
	s.SetPermissions("original")
	other := access.NewSession("original")
	other.SignOut()
	if wire, err := json.Marshal(reply); err != nil || string(wire) != `{"value":"saved"}` || reply.Failed() {
		t.Fatalf("unchanged authority lost its reply: %s (%v)", wire, err)
	}
	s.SetPermissions("reduced")
	s.SetPermissions("original")
	checkRetiredReply(t, reply, &logs)
}
