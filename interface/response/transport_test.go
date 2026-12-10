package response_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/action"
	"github.com/MemQL/OS/interface/response"
)

func TestGuardedActionOverHTTPSeparatesPublicReplyFromPrivateFailure(t *testing.T) {
	const (
		inputRef  = "ERR-00000000000000000000000000000000"
		scope     = "private-request-scope"
		diagnosis = "private refusal diagnosis"
		partial   = "unreleased partial result"
	)
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil)).With("operation", "update")
	guard := action.New(0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := response.Call(r.Context(), logger, func(ctx context.Context) (string, error) {
			result := "saved"
			err := guard.RunContext(ctx, func(context.Context) error {
				if r.URL.Path == "/refused" {
					result = partial
					return fmt.Errorf("%s: scope=%s reference=%s", diagnosis, r.URL.Query().Get("scope"), r.Header.Get("X-Request-Reference"))
				}
				return nil
			})
			return result, err
		})
		w.Header().Set("Content-Type", "application/json")
		if reply.Failed() {
			w.WriteHeader(http.StatusInternalServerError)
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(server.Close)
	post := func(path string, wantStatus int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Request-Reference", inputRef)
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != wantStatus || res.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("status = %d, content type = %q", res.StatusCode, res.Header.Get("Content-Type"))
		}
		for _, private := range []string{inputRef, scope, diagnosis, partial} {
			if bytes.Contains(body, []byte(private)) || strings.Contains(fmt.Sprint(res.Header), private) {
				t.Fatalf("HTTP response contained private value %q", private)
			}
		}
		return body
	}
	if got := strings.TrimSpace(string(post("/accepted", http.StatusOK))); got != `{"value":"saved"}` {
		t.Fatalf("successful reply = %s", got)
	}
	body := post("/refused?scope="+scope, http.StatusInternalServerError)
	server.Close()
	var record map[string]any
	if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
		t.Fatalf("expected a single server-side failure record: %v", err)
	}
	id, _ := record["error_id"].(string)
	if id == inputRef || !regexp.MustCompile(`^ERR-[0-9a-f]{32}$`).MatchString(id) || record["failure_kind"] != "error" || record["operation"] != "update" {
		t.Fatalf("invalid server-side failure record: %s", &logs)
	}
	var reply map[string]any
	if err := json.Unmarshal(body, &reply); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"error": map[string]any{
		"error_id": id,
		"message":  "Something went wrong. Contact an administrator with this reference.",
	}}
	if !reflect.DeepEqual(reply, want) {
		t.Fatalf("public failure response differs from its safe server reference: %s", body)
	}
	for _, private := range []string{inputRef, scope, diagnosis, partial} {
		if strings.Contains(logs.String(), private) {
			t.Fatalf("server log contained unfiltered request or failure text %q", private)
		}
	}
}
