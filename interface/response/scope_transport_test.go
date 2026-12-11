package response_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/loading"
	"github.com/MemQL/OS/interface/response"
)

func TestHTTPReadCompletingAfterPermissionsChange(t *testing.T) {
	session := access.NewSession("full")
	defer session.SignOut()
	first := session.Scope()
	started := make(chan context.Context, 1)
	resume := make(chan struct{})
	finishOld := sync.OnceFunc(func() { close(resume) })
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope := session.Scope()
		ctx, release := scope.Bind(r.Context())
		defer release()
		reply := response.Call(ctx, logger, func(ctx context.Context) (string, error) {
			if scope == first {
				started <- ctx
				<-resume // The old source finishes even after cancellation.
				return "previous selection", nil
			}
			return "current selection", nil
		})
		if reply.Failed() {
			w.WriteHeader(http.StatusForbidden)
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer server.Close()
	defer finishOld()
	client := server.Client()
	client.Timeout = 5 * time.Second
	type result struct {
		body   []byte
		status int
		err    error
	}
	get := func() result {
		r, err := client.Get(server.URL + "/records")
		if err != nil {
			return result{err: err}
		}
		defer r.Body.Close()
		body, err := io.ReadAll(r.Body)
		return result{body, r.StatusCode, err}
	}

	old := make(chan result, 1)
	go func() { old <- get() }()
	var oldContext context.Context
	select {
	case oldContext = <-started:
	case r := <-old:
		t.Fatalf("first request finished before reading: %+v", r)
	}
	session.SetPermissions("reduced")
	if fresh := get(); fresh.err != nil || fresh.status != http.StatusOK || string(bytes.TrimSpace(fresh.body)) != `{"value":"current selection"}` {
		t.Fatalf("new request: %+v", fresh)
	}
	select {
	case <-oldContext.Done():
	case <-time.After(client.Timeout):
		t.Fatal("previous read context remained active")
	}
	finishOld()
	late := <-old
	if late.err != nil || late.status != http.StatusForbidden {
		t.Fatalf("late request: %+v", late)
	}
	var incident struct {
		ID string `json:"error_id"`
	}
	if err := json.Unmarshal(logs.Bytes(), &incident); err != nil || incident.ID == "" {
		t.Fatalf("expected one private incident record: %v", err)
	}
	want := map[string]any{"error": map[string]any{
		"error_id": incident.ID, "message": "Something went wrong. Contact an administrator with this reference.",
	}}
	var got map[string]any
	if err := json.Unmarshal(late.body, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected late response: %s", late.body)
	}
}

func TestBufferedReadCannotReplaceANewerSameKeyResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := access.NewSession("full")
		receiver := access.NewSession("full")
		defer server.SignOut()
		defer receiver.SignOut()
		first := server.Scope()
		buffered := make(chan []byte, 1)
		deliver := make(chan struct{})
		release := sync.OnceFunc(func() { close(deliver) })
		defer release()

		loader := loading.New(func(_ context.Context, key string) (string, error) {
			scope := server.Scope()
			reply := response.Call(scope.Context(), nil, func(context.Context) (string, error) {
				if scope == first {
					return key + " before", nil
				}
				return key + " after", nil
			})
			wire, err := json.Marshal(reply)
			if err != nil {
				return "", err
			}
			if scope == first {
				buffered <- wire
				<-deliver // Bytes left the server while the caller still had access.
			}
			var body struct{ Value string }
			err = json.Unmarshal(wire, &body)
			return body.Value, err
		})

		loader.Load(receiver.Scope().Context(), "records")
		if wire := <-buffered; string(wire) != `{"value":"records before"}` {
			t.Fatalf("old reply was not an authorized success: %s", wire)
		}
		server.SetPermissions("reduced")
		receiver.SetPermissions("reduced")
		<-loader.Load(receiver.Scope().Context(), "records")
		checkFresh := func() {
			t.Helper()
			if got := loader.Snapshot(); got.Err != nil || !got.HasValue || got.Value != "records after" {
				t.Fatalf("receiving loader: %+v", got)
			}
		}
		checkFresh()
		release()
		synctest.Wait()
		checkFresh()
	})
}
