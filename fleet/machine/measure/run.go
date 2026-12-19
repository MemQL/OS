package measure

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/OS/fleet/machine/modelcall"
	"github.com/santhosh-tekuri/jsonschema/v5"
)

type Runner struct {
	Client  modelcall.Client
	Runtime interface {
		Unload(context.Context, string) error
		Loaded(context.Context, string) (Loaded, bool, error)
	}
	Judges map[string]Judge
}
type Options struct {
	Model                                string
	Cold, Warm                           int
	ContextTokens, MaxOutputTokens, Seed int64
	Progress                             func(Call)
}

func (r Runner) Run(ctx context.Context, cases []Case, o Options) (Report, error) {
	var out Report
	if o.Model == "" || o.Cold < 0 || o.Warm < 0 || o.Cold+o.Warm <= 0 || len(cases) == 0 {
		return out, fmt.Errorf("missing model, cases or passes")
	}
	schemas := map[string]*jsonschema.Schema{}
	groups := map[string][]Case{}
	var keys []string
	for _, c := range cases {
		if err := c.check(); err != nil {
			return out, err
		}
		if r.Judges[c.Judge.Name] == nil {
			return out, fmt.Errorf("missing judge %s", c.Judge.Name)
		}
		if schemas[c.ID] != nil {
			return out, fmt.Errorf("duplicate id %s", c.ID)
		}
		schema, err := compile(c.Request.Schema)
		if err != nil {
			return out, err
		}
		schemas[c.ID] = schema
		if groups[c.Kind] == nil {
			keys = append(keys, c.Kind)
		}
		groups[c.Kind] = append(groups[c.Kind], c)
	}
	out = Report{Format: Format, When: time.Now().UTC().Format(time.RFC3339), Model: Model{Name: o.Model}, Options: OptionsIs{o.Cold, o.Warm, o.ContextTokens, o.MaxOutputTokens, o.Seed}}
	ask := func(c Case, pass int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if pass == 0 {
			if err := r.Runtime.Unload(ctx, o.Model); err != nil {
				return err
			}
		}
		call := r.call(ctx, c, schemas[c.ID], o)
		call.Pass = pass
		call.Cold = pass == 0
		out.Calls = append(out.Calls, call)
		if o.Progress != nil {
			o.Progress(call)
		}
		if out.Model.Loaded.Bytes == 0 {
			loaded, ok, err := r.Runtime.Loaded(ctx, o.Model)
			if err != nil {
				return err
			}
			if ok {
				out.Model.Loaded = loaded
			}
		}
		return ctx.Err()
	}
	for i := 0; i < o.Cold; i++ {
		for _, k := range keys {
			g := groups[k]
			if err := ask(g[i%len(g)], 0); err != nil {
				return out, err
			}
		}
	}
	for i := 1; i <= o.Warm; i++ {
		for _, c := range cases {
			if err := ask(c, i); err != nil {
				return out, err
			}
		}
	}
	for _, k := range keys {
		out.Kinds = append(out.Kinds, summarize(k, groups[k], out.Calls))
	}
	return out, nil
}
func (r Runner) call(ctx context.Context, c Case, schema *jsonschema.Schema, o Options) Call {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.Request.AnswerWithin)*time.Second)
	defer cancel()
	call := Call{Case: c.ID, Kind: c.Kind}
	req := modelcall.ChatRequest{Model: o.Model, Schema: c.Request.Schema, Params: modelcall.Params{TemperatureSet: true, SeedSet: true, Seed: o.Seed, ContextTokens: o.ContextTokens, MaxOutputTokens: o.MaxOutputTokens}}
	for _, m := range c.Request.Messages {
		req.Messages = append(req.Messages, modelcall.Message{Role: m.Role, Content: m.Text})
	}
	var buf strings.Builder
	start := time.Now()
	result, err := r.Client.Chat(ctx, req, func(piece string) error {
		if buf.Len()+len(piece) > 16*1024 {
			return fmt.Errorf("answer too long")
		}
		if buf.Len() == 0 {
			call.FirstPieceSeconds = time.Since(start).Seconds()
		}
		buf.WriteString(piece)
		return nil
	})
	call.Seconds = time.Since(start).Seconds()
	call.LoadSeconds = result.Times.Load.Seconds()
	call.PromptSeconds = result.Times.Prompt.Seconds()
	call.OutputSeconds = result.Times.Output.Seconds()
	call.Finish = result.FinishReason
	call.ModelAnswered = result.Usage.Model
	call.SchemaInPrompt = result.SchemaInPrompt
	call.TokensIn = result.Usage.InputTokens
	call.TokensInCached = result.Usage.CachedInputTokens
	call.TokensOut = result.Usage.OutputTokens
	if call.OutputSeconds > 0 {
		call.TokensPerSecond = float64(call.TokensOut) / call.OutputSeconds
	}
	if ctx.Err() != nil {
		call.Refused = "expired"
		call.Error = ctx.Err().Error()
		return call
	}
	if err == nil && (!result.RuntimeCompleted || call.Finish == modelcall.FinishLength) {
		err = fmt.Errorf("incomplete response")
	}
	if err != nil {
		call.Refused = "model_failed"
		call.Error = err.Error()
		return call
	}
	call.Answer = buf.String()
	var value any
	if err = uniqueJSON([]byte(call.Answer)); err == nil {
		err = json.Unmarshal([]byte(call.Answer), &value)
	}
	if err == nil {
		err = schema.Validate(value)
	}
	if err != nil {
		call.SchemaProblem = err.Error()
		return call
	}
	call.FitsSchema = true
	v := r.Judges[c.Judge.Name](c.Judge.With, []byte(call.Answer))
	call.Problems = v.Problems
	call.Asked = v.Asked
	call.Did = v.Did
	call.Passed = len(v.Problems) == 0
	return call
}
func middle(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	slices.Sort(v)
	return (v[(len(v)-1)/2] + v[len(v)/2]) / 2
}
