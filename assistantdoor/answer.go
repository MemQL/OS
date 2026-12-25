package assistantdoor

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/interface/response"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxResultBytes is the size a tool that reads rows keeps its value under.
// answer itself cuts nothing.
const maxResultBytes = 100_000

// refusal says why the door does not do what was asked, in words fixed for
// each code. It never holds what was sent.
type refusal struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Inputs names the inputs that are missing or wrong.
	Inputs            []string `json:"inputs,omitempty"`
	RetryAfterSeconds int      `json:"retryAfterSeconds,omitempty"`
	// Work is where a refused action is on record.
	Work *workIDs `json:"work,omitempty"`
	// undecided is whether nobody could say yet whether the person approves what was
	// asked. The same call may ask again, and there is nothing to record of this one.
	undecided bool
}

func (r *refusal) Error() string { return "refused: " + r.Code }

var refusalMessages = map[string]string{
	"not_offered":        "This is not open to assistants.",
	"not_allowed":        "Your role or this record does not allow this.",
	"invalid_input":      "Some of what was sent is missing or wrong.",
	"stale_offer":        "This changed since it was last described.",
	"needs_confirmation": "This needs you, signed in.",
	"try_again":          "This cannot be done just now. Try again shortly.",
	"waiting":            "This waits for you to approve it with your passkey. Ask again to see whether you have.",
	"declined":           "You declined this, and nothing was changed.",
	"approval_ended":     "This approval cannot be used, or not any longer. It may have been used already, or what would happen has changed: read again before you ask for the change again.",
}

// refuse makes the refusal of a code. inputs are the names of the inputs at
// fault, never their values.
func refuse(code string, inputs ...string) *refusal {
	message, known := refusalMessages[code]
	if !known {
		panic("assistantdoor: no refusal has the code " + code)
	}
	return &refusal{Code: code, Message: message, Inputs: inputs}
}

// tryAgain is the refusal of a call that may be made again after that long.
func tryAgain(seconds int) *refusal {
	r := refuse("try_again")
	r.RetryAfterSeconds = seconds
	return r
}

// failureOf is a failure as its answer tells it: with the Engine's reference,
// when it is a call the Engine refused or failed.
func failureOf(err error) error {
	var call *app.QueryRefusal
	if errors.As(err, &call) && call != nil {
		return response.WithEngineReference(err, call.Reference)
	}
	return err
}

// referenceOf is the reference that answer gives for a failure of op, for what
// writes the failure down. ctx is the one op was given.
func referenceOf(ctx context.Context, err error) string {
	return response.Reference(ctx, failureOf(err))
}

// answer runs op and writes what became of it as one text block holding one
// JSON object with one key: "value", "refused" or "error". An assistant's page
// is given only the first text block of a result, which is why there is one.
//
// op returns the value, or a *refusal as its error, or any other error. A
// failure, a panic included, shows only the fixed public message and a
// reference; a call the Engine refused or failed keeps the Engine's.
func answer(ctx context.Context, logger *slog.Logger, op func(context.Context) (any, error)) *mcp.CallToolResult {
	var refused *refusal
	reply := response.Call(ctx, logger, func(ctx context.Context) (any, error) {
		value, err := op(ctx)
		var no *refusal
		if errors.As(err, &no) && no != nil {
			refused = no
			return nil, nil
		}
		return value, failureOf(err)
	})
	// Neither can fail to encode: a refusal is plain text and numbers, and a
	// reply's value was encoded inside Call.
	var text []byte
	failed := reply.Failed()
	if refused != nil && !failed {
		text, _ = json.Marshal(struct {
			Refused *refusal `json:"refused"`
		}{refused})
		failed = true
	} else {
		text, _ = reply.MarshalJSON()
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(text)}},
		IsError: failed,
	}
}
