package assistantdoor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/interface/response"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	engineReference = "ERR-0123456789abcdef0123456789abcdef"
	failureShape    = `^\{"error":\{"message":"Something went wrong\. Contact an administrator with this reference\.","error_id":"ERR-[0-9a-f]{32}"\}\}$`
)

// answered runs op through answer and returns its one text block.
func answered(t *testing.T, logger *slog.Logger, op func(context.Context) (any, error)) (string, bool) {
	t.Helper()
	result := answer(t.Context(), logger, op)
	if len(result.Content) != 1 || result.StructuredContent != nil {
		t.Fatalf("want one block and no structured content, got %d and %v", len(result.Content), result.StructuredContent)
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("want a text block, got %T", result.Content[0])
	}
	return text.Text, result.IsError
}

func returns(value any, err error) func(context.Context) (any, error) {
	return func(context.Context) (any, error) { return value, err }
}

func TestAnswerHasThreeShapes(t *testing.T) {
	exact := func(s string) string { return "^" + regexp.QuoteMeta(s) + "$" }
	lost := errors.New("pq: relation x does not exist")
	for _, tc := range []struct {
		name   string
		op     func(context.Context) (any, error)
		want   string
		failed bool
	}{
		{"a value", returns(map[string]any{"a": 1}, nil), exact(`{"value":{"a":1}}`), false},
		{"a refusal", returns(nil, refuse("not_allowed")),
			exact(`{"refused":{"code":"not_allowed","message":"Your role or this record does not allow this."}}`), true},
		{"a refusal that was wrapped, with a partial value", returns("secret", fmt.Errorf("finding it: %w", refuse("not_offered"))),
			exact(`{"refused":{"code":"not_offered","message":"This is not open to assistants."}}`), true},
		{"a wrong input", returns("secret", refuse("invalid_input", "metric")),
			exact(`{"refused":{"code":"invalid_input","message":"Some of what was sent is missing or wrong.","inputs":["metric"]}}`), true},
		{"a failure", returns("secret", lost), failureShape, true},
		{"a panic", func(context.Context) (any, error) { panic("pq: relation x") }, failureShape, true},
		{"a value that cannot be written", returns(make(chan int), nil), failureShape, true},
		{"a failure with the Engine's reference", returns(nil, response.WithEngineReference(lost, engineReference)),
			exact(`{"error":{"message":"Something went wrong. Contact an administrator with this reference.","error_id":"` + engineReference + `"}}`), true},
		{"a call the Engine refused", returns(nil, fmt.Errorf("reading: %w", &app.QueryRefusal{Code: "Unknown", Status: 500, Reference: engineReference})),
			exact(`{"error":{"message":"Something went wrong. Contact an administrator with this reference.","error_id":"` + engineReference + `"}}`), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, failed := answered(t, quiet(), tc.op)
			if !regexp.MustCompile(tc.want).MatchString(text) {
				t.Errorf("text %s, want %s", text, tc.want)
			}
			if failed != tc.failed {
				t.Errorf("IsError %v", failed)
			}
			if strings.Contains(text, "pq:") || strings.Contains(text, "secret") {
				t.Errorf("the answer holds what it must not: %s", text)
			}
		})
	}
}

func TestAFailureIsLoggedUnderTheReferenceItGives(t *testing.T) {
	var log bytes.Buffer
	text, _ := answered(t, slog.New(slog.NewTextHandler(&log, nil)), returns(nil, errors.New("lost")))
	id := regexp.MustCompile(`ERR-[0-9a-f]{32}`).FindString(text)
	if id == "" || !strings.Contains(log.String(), id) {
		t.Errorf("answer %s, log %s", text, log.String())
	}
}

// Whoever writes a failure down writes the reference its answer gives, whether
// that is the Engine's or the door's own.
func TestTheReferenceOfAFailureIsTheOneItsAnswerGives(t *testing.T) {
	refused := func(reference string) error {
		return &app.QueryRefusal{Code: "Unknown", Status: 500, Reference: reference}
	}
	for name, tc := range map[string]struct {
		err    error
		engine bool // the reference is the Engine's
	}{
		"a failure of the door's own":        {errors.New("lost"), false},
		"a call the Engine failed":           {refused(engineReference), true},
		"a call the Engine failed, wrapped":  {fmt.Errorf("reading: %w", refused(engineReference)), true},
		"a reference that is no reference":   {refused("ERR-1"), false},
		"a call the Engine failed with none": {refused(""), false},
	} {
		t.Run(name, func(t *testing.T) {
			var written string
			text, _ := answered(t, quiet(), func(ctx context.Context) (any, error) {
				written = referenceOf(ctx, tc.err)
				return nil, tc.err
			})
			if given := reference.FindString(text); given == "" || given != written || (given == engineReference) != tc.engine {
				t.Errorf("wrote down %q and answered %s", written, text)
			}
		})
	}
}

func TestEveryRefusalHasItsWords(t *testing.T) {
	for code, message := range map[string]string{
		"not_offered":        "This is not open to assistants.",
		"not_allowed":        "Your role or this record does not allow this.",
		"invalid_input":      "Some of what was sent is missing or wrong.",
		"stale_offer":        "This changed since it was last described.",
		"needs_confirmation": "This needs you, signed in.",
		"try_again":          "This cannot be done just now. Try again shortly.",
	} {
		r := refuse(code)
		if r.Code != code || r.Message != message || r.Error() == "" {
			t.Errorf("%s: %+v", code, r)
		}
	}
	later := refuse("try_again")
	later.RetryAfterSeconds = 7
	want := `{"refused":{"code":"try_again","message":"This cannot be done just now. Try again shortly.","retryAfterSeconds":7}}`
	if text, _ := answered(t, quiet(), returns(nil, later)); text != want {
		t.Errorf("text %s", text)
	}
}
