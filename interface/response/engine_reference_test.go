package response_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/response"
)

const engineRef = "ERR-0123456789abcdef0123456789abcdef"

type claimedReference struct{}

func (claimedReference) Error() string     { return "private diagnosis " + engineRef }
func (claimedReference) Reference() string { return engineRef }

func publicFailureReference(t *testing.T, reply response.Reply) string {
	t.Helper()
	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	var envelope map[string]map[string]string
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	failure := envelope["error"]
	id := failure["error_id"]
	if !reply.Failed() || len(envelope) != 1 || len(failure) != 2 ||
		failure["message"] != "Something went wrong. Contact an administrator with this reference." ||
		!regexp.MustCompile(`^ERR-[0-9a-f]{32}$`).MatchString(id) {
		t.Fatalf("unexpected public failure %s", raw)
	}
	return id
}

func TestEngineOperationReferenceLinksTheReplyAndBothPrivateLogs(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	cause := errors.New("private engine diagnostic")
	trusted := response.WithEngineReference(cause, engineRef)
	if !errors.Is(trusted, cause) || response.WithEngineReference(nil, engineRef) != nil {
		t.Fatal("attaching a reference changed the underlying failure")
	}
	reply := response.Call(t.Context(), logger, func(ctx context.Context) (int, error) {
		response.Logger(ctx).WarnContext(ctx, "read started")
		return 9, trusted
	})
	if id := publicFailureReference(t, reply); id != engineRef {
		t.Fatalf("public reference = %q, want Engine's %q", id, engineRef)
	}
	decoder := json.NewDecoder(&logs)
	var before, final map[string]any
	if err := decoder.Decode(&before); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&final); err != nil {
		t.Fatal(err)
	}
	local, _ := before["error_id"].(string)
	if local == "" || local == engineRef || final["local_error_id"] != local ||
		final["error_id"] != engineRef || final["stage"] != "operation" || final["failure_kind"] != "error" {
		t.Fatalf("disconnected private records: %v and %v", before, final)
	}
}

func TestOnlyAnExplicitEngineOperationFailureCanSupplyAReference(t *testing.T) {
	annotated := response.WithEngineReference(errors.New("private"), engineRef)
	operation := func(err error) func(context.Context) (any, error) {
		return func(context.Context) (any, error) { return "private result", err }
	}
	cases := map[string]func(context.Context) (any, error){
		"error text":       operation(errors.New(engineRef)),
		"reference method": operation(claimedReference{}),
		"nested marker":    operation(fmt.Errorf("another failure: %w", annotated)),
		"panic":            func(context.Context) (any, error) { panic(annotated) },
		"encoder": func(context.Context) (any, error) {
			return encodedValue(func() ([]byte, error) { return nil, annotated }), nil
		},
	}
	for _, invalid := range []string{"", engineRef + "\n", engineRef[:35], engineRef + "a", strings.ToUpper(engineRef), "REF-" + engineRef[4:], "private diagnostic"} {
		cases["invalid "+invalid] = operation(response.WithEngineReference(annotated, invalid))
	}
	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			reply := response.Call(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)), call)
			id := publicFailureReference(t, reply)
			var record map[string]any
			if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
				t.Fatal(err)
			}
			if id == engineRef || record["error_id"] != id || record["local_error_id"] != nil {
				t.Fatalf("unexpected private correlation: %v", record)
			}
		})
	}
}

// An operation can write down its own failure under the reference the caller is
// given for it.
func TestAnOperationKnowsTheReferenceOfItsFailure(t *testing.T) {
	failed := errors.New("private")
	for name, tc := range map[string]struct {
		err    error
		engine bool // the reference is the Engine's
	}{
		"a failure of its own":            {failed, false},
		"a failure of the Engine's":       {response.WithEngineReference(failed, engineRef), true},
		"an Engine's reference in a text": {errors.New(engineRef), false},
		"an Engine's that is malformed":   {response.WithEngineReference(failed, engineRef+"a"), false},
		"an Engine's that was wrapped":    {fmt.Errorf("reading: %w", response.WithEngineReference(failed, engineRef)), false},
	} {
		t.Run(name, func(t *testing.T) {
			var known string
			reply := response.Call(t.Context(), slog.New(slog.DiscardHandler), func(ctx context.Context) (int, error) {
				known = response.Reference(ctx, tc.err)
				return 0, tc.err
			})
			if id := publicFailureReference(t, reply); id != known || (id == engineRef) != tc.engine {
				t.Errorf("the operation knew %q and the caller is given %q", known, id)
			}
		})
	}
	if id := response.Reference(t.Context(), failed); id != "" {
		t.Errorf("outside a call the reference is %q", id)
	}
}

func TestRetiringAccessWithholdsAnEngineReference(t *testing.T) {
	for _, when := range []string{"during operation", "before delivery"} {
		t.Run(when, func(t *testing.T) {
			s := access.NewSession("current")
			ctx, release := s.Scope().Bind(t.Context())
			defer release()
			var logs bytes.Buffer
			reply := response.Call(ctx, slog.New(slog.NewJSONHandler(&logs, nil)), func(context.Context) (int, error) {
				if when == "during operation" {
					s.SignOut()
				}
				return 9, response.WithEngineReference(errors.New("private"), engineRef)
			})
			if when == "before delivery" {
				s.SetPermissions("reduced")
			}
			id := publicFailureReference(t, reply)
			if id == engineRef {
				t.Fatal("retired scope disclosed the Engine reference")
			}
			decoder := json.NewDecoder(&logs)
			if when == "before delivery" {
				var refusal map[string]any
				if err := decoder.Decode(&refusal); err != nil || refusal["error_id"] != engineRef {
					t.Fatalf("missing original refusal: %v (%v)", refusal, err)
				}
			}
			var final map[string]any
			if err := decoder.Decode(&final); err != nil || final["failure_kind"] != "access_changed" || final["error_id"] != id {
				t.Fatalf("missing access-change receipt: %v (%v)", final, err)
			}
			if err := decoder.Decode(&final); err != io.EOF {
				t.Fatalf("unexpected additional receipt: %v (%v)", final, err)
			}
		})
	}
}
