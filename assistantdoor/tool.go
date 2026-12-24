package assistantdoor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// tool is one tool the door offers. newTool is the only way to make one, so
// that everything a tool does happens inside answer: the library runs tools on
// goroutines of its own, where a panic would end the node, and words its own
// refusals with what was sent.
type tool struct {
	def mcp.Tool
	run func(ctx context.Context, r *http.Request, who app.Assistant, arguments json.RawMessage) (any, error)
}

// newTool makes a tool that takes the inputs In, a struct whose JSON names are
// the inputs' names; one without omitempty is required. The schema is made
// here, so call it when the door is mounted and not for each request.
//
// op is given the request to run its calls with, which carries the call's
// deadline, and returns what answer takes. A name among its inputs that it
// refuses is one of In's.
func newTool[In any](def mcp.Tool, op func(ctx context.Context, r *http.Request, who app.Assistant, in In) (any, error)) tool {
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(fmt.Sprintf("assistantdoor: the inputs of %s: %v", def.Name, err))
	}
	def.InputSchema = schema
	return tool{def: def, run: func(ctx context.Context, r *http.Request, who app.Assistant, arguments json.RawMessage) (any, error) {
		in, err := decode[In](schema, arguments)
		if err != nil {
			return nil, err
		}
		return op(ctx, r, who, in)
	}}
}

// add puts the tool on the server of one request. Every tool goes through here,
// so every call of every tool is held to the caller's limit and to a deadline.
func (t tool) add(d *door, s *mcp.Server, r *http.Request, who app.Assistant) {
	def := t.def
	s.AddTool(&def, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return answer(ctx, d.logger, func(ctx context.Context) (any, error) {
			// Asked first: a refused call has nothing of it read and runs
			// nothing.
			if ok, seconds, first := d.limits.take(who.UserID, who.Label, def.Name); !ok {
				if first {
					d.logger.Info("the door for assistants is holding a caller to its limit",
						"assistant", who.Label, "person", who.UserID, "tool", def.Name)
				}
				return nil, tryAgain(seconds)
			}
			return t.inTime(ctx, d, r, who, req.Params.Arguments)
		}), nil
	})
}

// inTime runs the tool with a deadline, on its context and on the request it
// runs its calls with. A tool that only reads, and had no answer when its time was
// up, may simply be tried again. That goes for a refusal too: it may say no more
// than that a right could not be read any longer. One that changes something may
// not: whether the change happened is then not known.
func (t tool) inTime(ctx context.Context, d *door, r *http.Request, who app.Assistant, arguments json.RawMessage) (any, error) {
	end := time.Now().Add(d.deadline)
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	calls, stop := context.WithDeadline(r.Context(), end)
	defer stop()
	value, err := t.run(ctx, r.WithContext(calls), who, arguments)
	reads := t.def.Annotations != nil && t.def.Annotations.ReadOnlyHint
	if err == nil || !reads || time.Now().Before(end) {
		return value, err
	}
	d.logger.Info("a read for an assistant passed its deadline", "assistant", who.Label, "tool", t.def.Name, "cause", err)
	return nil, tryAgain(slowRetrySeconds)
}

// inputName is what a name has to look like to be given back in a refusal. An
// unknown name is the sender's text.
var inputName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// maxNamedInputs is the most names a refusal gives.
const maxNamedInputs = 10

// wrongInputs refuses what was sent, by the names of the inputs at fault.
func wrongInputs(names []string) *refusal {
	var said []string
	for _, name := range names {
		if inputName.MatchString(name) {
			said = append(said, name)
		}
	}
	slices.Sort(said)
	said = slices.Compact(said)
	return refuse("invalid_input", said[:min(len(said), maxNamedInputs)]...)
}

// decode reads a tool's arguments, and refuses them by name: an input the tool
// does not have, one that is missing, and one of the wrong kind. It never
// gives back a value.
//
// A number in an input that takes any value is a json.Number, which has every
// digit that was sent.
func decode[In any](schema *jsonschema.Schema, arguments json.RawMessage) (In, error) {
	var in, none In
	given := map[string]json.RawMessage{}
	if len(arguments) > 0 && json.Unmarshal(arguments, &given) != nil {
		return none, refuse("invalid_input", "arguments")
	}
	var wrong []string
	for name, value := range given {
		if _, has := schema.Properties[name]; !has {
			wrong = append(wrong, name)
			continue
		}
		// One at a time, so that each that fails is known by its name.
		one, err := json.Marshal(map[string]json.RawMessage{name: value})
		reader := json.NewDecoder(bytes.NewReader(one))
		reader.UseNumber()
		if err != nil || reader.Decode(&in) != nil {
			wrong = append(wrong, name)
		}
	}
	for _, name := range schema.Required {
		if value, ok := given[name]; !ok || string(value) == "null" {
			wrong = append(wrong, name)
		}
	}
	if len(wrong) > 0 {
		return none, wrongInputs(wrong)
	}
	return in, nil
}
