package machine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/modelcall"
)

type message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type job struct {
	Nothing                   bool
	Ticket                    string
	Attempt                   int
	Model                     string
	Messages                  []message
	Schema                    json.RawMessage
	Deadline                  time.Time
	MaxAnswerBytes, Heartbeat int
}
type answer struct {
	Attempt int             `json:"attempt"`
	Model   string          `json:"model"`
	JSON    json.RawMessage `json:"json,omitempty"`
	Failure string          `json:"failure,omitempty"`
	Seconds float64         `json:"seconds"`
	In      int64           `json:"tokensIn,omitempty"`
	Out     int64           `json:"tokensOut,omitempty"`
}

var ticket = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

func (c *Client) selfTest(ctx context.Context, name string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	j := job{Model: name, MaxAnswerBytes: contract.MaxAnswerBytes, Schema: json.RawMessage(`{"type":"object","properties":{"ready":{"type":"string","enum":["yes"]}},"required":["ready"],"additionalProperties":false}`)}
	j.Messages = []message{{Role: "user", Text: `Reply with the JSON object {"ready":"yes"}.`}}
	a := c.infer(ctx, j, &atomic.Int64{})
	if a.Failure != "" || a.Seconds <= 0 {
		return 0, ErrTest
	}
	return float64(a.Out) / a.Seconds, nil
}

func (c *Client) infer(ctx context.Context, j job, progress *atomic.Int64) answer {
	a := answer{Attempt: j.Attempt, Model: j.Model, Failure: "model_failed"}
	schema, err := contract.Compile(j.Schema)
	if err != nil {
		return a
	}
	messages, err := json.Marshal(j.Messages)
	if err != nil || len(j.Messages) == 0 || len(messages) > contract.MaxMessagesBytes {
		return a
	}
	req := modelcall.ChatRequest{Model: j.Model, Schema: j.Schema, Params: modelcall.Params{TemperatureSet: true, SeedSet: true, Seed: 7, ContextTokens: 8192, MaxOutputTokens: 2048}}
	for _, m := range j.Messages {
		if m.Role != "user" && m.Role != "assistant" && m.Role != "system" || strings.TrimSpace(m.Text) == "" {
			return a
		}
		req.Messages = append(req.Messages, modelcall.Message{Role: m.Role, Content: m.Text})
	}
	var data bytes.Buffer
	start := time.Now()
	idleCtx, stop := context.WithCancel(ctx)
	defer stop()
	idle := time.AfterFunc(modelcall.DefaultIdleTimeout, stop)
	defer idle.Stop()
	idleCtx = modelcall.WithRuntimeProgress(idleCtx, func() { idle.Reset(modelcall.DefaultIdleTimeout) })
	result, err := modelcall.NewOllama(c.runtime, c.local).Chat(idleCtx, req, func(s string) error {
		if data.Len()+len(s) > j.MaxAnswerBytes {
			a.Failure = "too_large"
			return errProtocol
		}
		idle.Reset(modelcall.DefaultIdleTimeout)
		data.WriteString(s)
		progress.Store(int64(data.Len()))
		return nil
	})
	a.Seconds = min(time.Since(start).Seconds(), 600)
	if err != nil && strings.Contains(err.Error(), "input length exceeds the context length") || result.FinishReason == modelcall.FinishLength {
		a.Failure = "too_large"
		return a
	}
	if err != nil || idleCtx.Err() != nil || !result.RuntimeCompleted || result.FinishReason != modelcall.FinishStop || result.Usage.Model != j.Model || contract.Validate(schema, data.Bytes()) != nil {
		return a
	}
	a.In, a.Out = result.Usage.InputTokens, result.Usage.OutputTokens
	a.JSON = data.Bytes()
	a.Failure = ""
	return a
}

func (c *Client) execute(ctx context.Context, key string, j job) error {
	ctx, cancel := context.WithDeadline(ctx, j.Deadline)
	var progress atomic.Int64
	done := make(chan struct{})
	ready := make(chan answer, 1)
	go func() { defer close(done); ready <- c.infer(ctx, j, &progress) }()
	defer func() { cancel(); <-done }()
	ticks := time.NewTicker(time.Duration(j.Heartbeat) * time.Second)
	defer ticks.Stop()
	path := "calls/" + j.Ticket + "/"
	for {
		select {
		case <-ctx.Done():
			return errStale
		case <-ticks.C:
			var res struct{ Continue bool }
			if err := c.post(ctx, path+"alive", key, map[string]any{"attempt": j.Attempt, "progress": progress.Load()}, &res); err != nil {
				return err
			}
			if !res.Continue {
				return errStale
			}
		case a := <-ready:
			for attempt := 0; ; attempt++ {
				if ctx.Err() != nil {
					return errStale
				}
				var res struct{ Accepted bool }
				err := c.post(ctx, path+"answer", key, a, &res)
				if err == ErrOffline && attempt < 2 && sleep(ctx, time.Duration(attempt+1)*time.Second) {
					continue
				}
				if err != nil {
					return err
				}
				if !res.Accepted {
					return errStale
				}
				return nil
			}
		}
	}
}

func (c *Client) once(ctx context.Context, s *Settings, key string, state func(string)) error {
	if s.AnyModel {
		if err := c.refresh(ctx, s); err != nil {
			return err
		}
	}
	offers := []map[string]any{}
	allowed := map[string]Model{}
	var gate error = errModels
	for _, m := range s.Models {
		if e := c.available(ctx, m, s.AllowBattery); e != nil {
			gate = e
			continue
		}
		allowed[m.Name] = m
		offers = append(offers, map[string]any{"name": m.Name, "tested": true, "context": 8192, "speed": m.Speed})
	}
	// A machine that offers any model stays in touch without one, so that its
	// person sees that this is what is missing.
	if len(offers) == 0 && !s.AnyModel {
		return gate
	}
	if state != nil {
		switch {
		case len(offers) > 0:
			state("waiting for work")
		case gate != errModels:
			state(gate.Error())
		default:
			state(NoModel)
		}
	}
	var j job
	if err := c.post(ctx, "work", key, map[string]any{"version": Version, "state": "ready", "models": offers}, &j); err != nil {
		return err
	}
	if j.Nothing {
		return nil
	}
	m, ok := allowed[j.Model]
	if !ok || !ticket.MatchString(j.Ticket) || j.Attempt < 1 || j.Attempt > 2 || j.MaxAnswerBytes <= 0 || j.MaxAnswerBytes > contract.MaxAnswerBytes || j.Heartbeat < 1 || j.Heartbeat > 600 || time.Until(j.Deadline) <= 0 || time.Until(j.Deadline) > 10*time.Minute {
		return errProtocol
	}
	if err := c.available(ctx, m, s.AllowBattery); err != nil {
		return err
	}
	if state != nil {
		state("working")
	}
	return c.execute(ctx, key, j)
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// Run holds at most one lease at a time. Cancellation stops the local
// runtime request and invalidates any poll still held by the instance.
func (c *Client) Run(ctx context.Context, s Settings, key string, state func(string)) error {
	if s.Instance != c.origin || !validID.MatchString(s.ID) || !validKey.MatchString(key) || len(s.Models) == 0 && !s.AnyModel || len(s.Models) > 100 {
		return errors.New("invalid pairing settings")
	}
	if state == nil {
		state = func(string) {}
	}
	online := false
	leave := func() {
		if !online {
			return
		}
		online = false
		shutdown, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()
		_ = c.Bye(shutdown, key)
	}
	defer leave()
	delay := time.Second
	for ctx.Err() == nil {
		err := c.once(ctx, &s, key, func(v string) { online = true; state(v) })
		if ctx.Err() != nil {
			break
		}
		if err == nil {
			delay = time.Second
			continue
		}
		switch err {
		case ErrRefused, errUpgrade:
			online = false
			delay = 5 * time.Minute
		case errStale:
			delay = time.Second
		case ErrOffline, errProtocol:
		default:
			leave()
			delay = 15 * time.Second
		}
		state(err.Error())
		if !sleep(ctx, delay) {
			break
		}
		delay = min(delay*2, time.Minute)
	}
	return nil
}
