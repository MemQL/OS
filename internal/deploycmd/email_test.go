package deploycmd

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

// TestEmailConnectionSendsTheKeyOnlyToItsBuiltin: the access key goes to the
// instance in one call, as the accessKey of builtin emailSetConnection, and
// comes back in no result and no error. A connection prints the endpoint and
// the key's fingerprint; each refusal, and a reason it does not know, is a
// fixed error of its own.
func TestEmailConnectionSendsTheKeyOnlyToItsBuiltin(t *testing.T) {
	const (
		endpoint    = "https://x.communication.azure.com"
		key         = "fixture-access-key-from-environment"
		fingerprint = "...ment"
	)
	// answering is the instance answering reason, with the key beside it;
	// calls are the calls it received, and carried those that held the key.
	answering := func(t *testing.T, reason string) (call Call, calls, carried *[]string) {
		calls, carried = new([]string), new([]string)
		return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			*calls = append(*calls, op)
			sent, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(op+string(sent), key) {
				*carried = append(*carried, op)
			}
			if want := map[string]any{"endpoint": endpoint, "accessKey": key}; op != "builtin emailSetConnection" || !maps.Equal(args, want) {
				t.Errorf("the command called %s with %d arguments, want builtin emailSetConnection with the endpoint and the key", op, len(args))
			}
			row := map[string]any{"reason": reason, "private": key}
			if reason == "ok" {
				row["endpoint"], row["fingerprint"] = endpoint, fingerprint
			}
			return []map[string]any{row}, nil
		}, calls, carried
	}

	call, calls, carried := answering(t, "ok")
	result, err := EmailConnection(t.Context(), call, endpoint, key)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"endpoint": endpoint, "status": "connected", "fingerprint": fingerprint}; !maps.Equal(result, want) {
		printed, _ := json.Marshal(result)
		if strings.Contains(string(printed), key) {
			t.Fatal("the connection's result holds the key")
		}
		t.Errorf("the connection returned %s, want %v", printed, want)
	}
	if want := []string{"builtin emailSetConnection"}; !slices.Equal(*calls, want) || !slices.Equal(*carried, want) {
		t.Errorf("the command made the calls %v, and the key went in %v, want both %v", *calls, *carried, want)
	}

	refusals := map[string]string{}
	for _, reason := range []string{"endpoint_invalid", "access_key_invalid", "connection_refused", "secret_name_ambiguous", "a reason it does not know", key} {
		call, _, carried := answering(t, reason)
		result, err := EmailConnection(t.Context(), call, endpoint, key)
		switch {
		case err == nil || result != nil:
			t.Errorf("the refusal %d answered %v (%v), want an error", len(refusals), result, err)
		case strings.Contains(err.Error(), key):
			t.Errorf("the refusal %d's error holds the key", len(refusals))
		case len(*carried) != 1:
			t.Errorf("the key went in %d calls, want 1", len(*carried))
		default:
			refusals[reason] = err.Error()
		}
	}
	unknown := refusals["a reason it does not know"]
	if refusals[key] != unknown {
		t.Errorf("two reasons the command does not know were told apart")
	}
	told := map[string]bool{unknown: true}
	for _, reason := range []string{"endpoint_invalid", "access_key_invalid", "connection_refused", "secret_name_ambiguous"} {
		if told[refusals[reason]] {
			t.Errorf("the refusal %s is not an error of its own: %q", reason, refusals[reason])
		}
		told[refusals[reason]] = true
	}
}
