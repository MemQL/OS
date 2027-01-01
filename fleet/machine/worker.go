package machine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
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
	Extension                 *contract.ExtensionTask
	Job                       *contract.Job // the commands of a job, instead of what is asked of a model
	Nothing                   bool
	Typed                     bool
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

// loading is how long a runtime may take to load a model, during which it says
// nothing. It gives up by itself about then. silence is for whatever comes after.
var loading, silence = 5 * time.Minute, modelcall.DefaultIdleTimeout

// beat is how often the instance hears of a machine that tests a model, and how soon one
// that is paused there asks whether it goes on. calm is how long a machine whose models
// are ready tests another one before it says so.
var beat, calm = 5 * time.Second, 20 * time.Second

// tested is refresh, during which the instance goes on hearing how far this machine is.
func (c *Client) tested(ctx context.Context, s *Settings, key string) error {
	if c.Glance == nil || time.Since(c.older) < 5*time.Minute {
		return c.refresh(ctx, s)
	}
	testing, stop := context.WithCancelCause(ctx)
	done, begin, some := make(chan struct{}), time.Now(), len(s.Models) > 0
	go func() {
		defer close(done)
		for sleep(testing, beat) {
			can := c.Glance()
			if can == nil || some && can.Models.State == contract.Ready && time.Since(begin) < calm {
				continue
			}
			if can.Models.State == contract.Ready {
				can.Models = contract.Part{State: contract.Getting, Percent: 99}
			}
			// It is heard to its end, so that it does not arrive after the next question.
			if err := c.idle(ctx, key, can); err == ErrPaused || err == ErrGone {
				stop(err)
				return
			}
		}
	}()
	err := c.refresh(testing, s)
	stop(nil)
	<-done
	if told := context.Cause(testing); told == ErrPaused || told == ErrGone {
		return told
	}
	return err
}

// idle is in touch with the instance, and takes no work.
func (c *Client) idle(ctx context.Context, key string, can *contract.Ability) error {
	ask := map[string]any{"version": Version, "state": "ready", "models": []any{}, "wait": 0}
	if can != nil {
		ask["can"] = can
	}
	return c.post(ctx, "work", key, ask, &job{})
}

// rest stops what goes on beside the work, or lets it go on.
func (c *Client) rest(resting bool) {
	if c.resting != resting && c.Rest != nil {
		c.Rest(resting)
	}
	c.resting = resting
}

func (c *Client) selfTest(ctx context.Context, name string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, loading+time.Minute)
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
	compile := contract.Compile
	if j.Typed {
		compile = contract.CompileTask
	}
	schema, err := compile(j.Schema)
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
	at, err := c.where()
	if err != nil {
		return a
	}
	first := silence
	if list, err := c.loaded(ctx); err == nil && !holds(list, j.Model) {
		c.own[j.Model] = true
		first = loading
	}
	idle := time.AfterFunc(first, stop)
	defer idle.Stop()
	idleCtx = modelcall.WithRuntimeProgress(idleCtx, func() { idle.Reset(silence) })
	result, err := modelcall.NewOllama(at, c.local).Chat(idleCtx, req, func(s string) error {
		if data.Len()+len(s) > j.MaxAnswerBytes {
			a.Failure = "too_large"
			if j.Typed {
				a.Failure = "truncated"
			}
			return errProtocol
		}
		idle.Reset(silence)
		data.WriteString(s)
		progress.Store(int64(data.Len()))
		return nil
	})
	a.Seconds = min(time.Since(start).Seconds(), 600)
	if err != nil && strings.Contains(err.Error(), "input length exceeds the context length") || result.FinishReason == modelcall.FinishLength {
		a.Failure = "too_large"
		if j.Typed && result.FinishReason == modelcall.FinishLength {
			a.Failure = "truncated"
		}
		return a
	}
	if err != nil || idleCtx.Err() != nil || !result.RuntimeCompleted || result.FinishReason != modelcall.FinishStop || result.Usage.Model != j.Model {
		if j.Typed && errors.Is(err, modelcall.ErrSchemaMismatch) && idleCtx.Err() == nil &&
			result.RuntimeCompleted && result.FinishReason == modelcall.FinishStop && result.Usage.Model == j.Model {
			a.Failure = "invalid_output"
		}
		return a
	}
	if contract.Validate(schema, data.Bytes()) != nil {
		if j.Typed {
			a.Failure = "invalid_output"
		}
		return a
	}
	a.In, a.Out = result.Usage.InputTokens, result.Usage.OutputTokens
	a.JSON = data.Bytes()
	a.Failure = ""
	return a
}

func (c *Client) execute(ctx context.Context, key string, j job) error {
	var progress atomic.Int64
	return c.attend(ctx, key, j, "calls/"+j.Ticket+"/", "answer", 3,
		func() any { return map[string]any{"attempt": j.Attempt, "progress": progress.Load()} },
		func(ctx context.Context) any { return c.infer(ctx, j, &progress) })
}

// attend does the work, says meanwhile that it goes on, and tells the instance the end, as
// often as it takes up to tries. It ends the work when the instance does not want it any
// more.
func (c *Client) attend(ctx context.Context, key string, j job, path, end string, tries int, beat func() any, work func(context.Context) any) error {
	ctx, cancel := context.WithDeadline(ctx, j.Deadline)
	done := make(chan struct{})
	ready := make(chan any, 1)
	go func() { defer close(done); ready <- work(ctx) }()
	defer func() { cancel(); <-done }()
	ticks := time.NewTicker(time.Duration(j.Heartbeat) * time.Second)
	defer ticks.Stop()
	for {
		select {
		case <-ctx.Done():
			return errStale
		case <-ticks.C:
			var res struct{ Continue bool }
			if err := c.post(ctx, path+"alive", key, beat(), &res); err != nil {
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
				err := c.post(ctx, path+end, key, a, &res)
				if err == ErrOffline && attempt < tries-1 && sleep(ctx, time.Duration(attempt+1)*time.Second) {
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
	var can *contract.Ability
	if c.Can != nil {
		can = c.Can()
	}
	if c.again && state != nil {
		state(InTouch) // what was wrong is no news until they are tested
	}
	c.again = false
	var gate error = errModels
	if s.AnyModel {
		if err := c.tested(ctx, s, key); err != nil {
			if err == ErrPaused || err == ErrGone || can == nil || ctx.Err() != nil {
				return err
			}
			gate = err
		}
	}
	has := s.Models
	if gate != errModels {
		has = nil // none is offered while this machine cannot be looked at
	}
	offers := []map[string]any{}
	allowed := map[string]Model{}
	for _, m := range has {
		if e := c.available(ctx, m, s.AllowBattery, false); e != nil {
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
	stands := Offering
	switch {
	case can == nil:
	case len(offers) == 0:
		stands = c.explain(can, s, gate)
	case can.Models.State == contract.Ready && (gate == ErrMemory || c.busy):
		can.Models, stands = contract.Tight, Tight
	}
	if state != nil {
		switch {
		case len(offers) > 0:
			state(stands)
		case can != nil:
			state(stands)
		case gate != errModels:
			state(gate.Error())
		default:
			state(NoModel)
		}
	}
	var j job
	ask := map[string]any{"version": Version, "state": "ready", "models": offers}
	if can != nil && time.Since(c.older) >= 5*time.Minute {
		current := *can
		current.Extensions = nil
		if c.Cockpit && c.ExtensionAgents && gate != errPower && time.Since(c.extensions.older) >= 5*time.Minute && c.canRunExtension(s.AllowBattery) {
			current.Extensions = c.extensions.inventory(ctx)
		}
		ask["can"] = &current
		if c.Bench != nil && current.Workbench.State == contract.Ready && time.Since(c.jobless) >= 5*time.Minute {
			ask["jobs"] = 1
		}
	}
	err := c.post(ctx, "work", key, ask, &j)
	// An instance that accepts drafts may predate the workspace field.
	// Only withdraw the new offer on that poll. Never downgrade a lease.
	if advertised, ok := ask["can"].(*contract.Ability); ok && (err == ErrRefused || err == errProtocol) &&
		slices.ContainsFunc(advertised.Extensions, func(e contract.Extension) bool { return e.Workspace }) {
		advertised.Extensions = textInventory(advertised.Extensions)
		j = job{}
		if err = c.post(ctx, "work", key, ask, &j); err == nil {
			c.extensions.legacyWorkspace = time.Now()
		}
	}
	// Fall back one capability at a time during rolling upgrades. Preserve
	// the workbench and model advertisements on pre-extension instances.
	if advertised, ok := ask["can"].(*contract.Ability); ok && len(advertised.Extensions) > 0 && (err == ErrRefused || err == errProtocol) {
		advertised.Extensions = nil
		j = job{}
		if err = c.post(ctx, "work", key, ask, &j); err == nil {
			c.extensions.older = time.Now()
		}
	}
	for _, newer := range []struct {
		word  string
		since *time.Time
	}{{"jobs", &c.jobless}, {"can", &c.older}} {
		if err != ErrRefused && err != errProtocol || ask[newer.word] == nil {
			continue
		}
		// An instance that does not know this yet, or one node of it while it is being
		// updated, refuses all of the request, as if the key were wrong.
		delete(ask, newer.word)
		j = job{}
		if err = c.post(ctx, "work", key, ask, &j); err == nil {
			*newer.since = time.Now()
		}
	}
	if err != nil {
		return err
	}
	if j.Extension != nil {
		current, _ := ask["can"].(*contract.Ability)
		if current == nil || !j.validExtension() || !offeredTask(current.Extensions, j.Extension) {
			return errProtocol
		}
		if state != nil {
			state("working")
		}
		return c.runAgent(ctx, key, j, s.AllowBattery)
	}
	if j.Nothing {
		return nil
	}
	if j.Job != nil {
		// A retry may have withdrawn the offer even though the workbench is ready.
		if ask["jobs"] != 1 || c.Bench == nil || !j.plain() {
			return errProtocol
		}
		if state != nil {
			state("working")
		}
		return c.do(ctx, key, j)
	}
	m, ok := allowed[j.Model]
	if !ok || !ticket.MatchString(j.Ticket) || j.Attempt < 1 || j.Attempt > 2 || j.MaxAnswerBytes <= 0 || j.MaxAnswerBytes > contract.MaxAnswerBytes || j.Heartbeat < 1 || j.Heartbeat > 600 || time.Until(j.Deadline) <= 0 || time.Until(j.Deadline) > 10*time.Minute {
		return errProtocol
	}
	if err := c.available(ctx, m, s.AllowBattery, true); err != nil {
		return err
	}
	if state != nil {
		state("working")
	}
	return c.execute(ctx, key, j)
}

// explain says why a machine that can run models offers none right now: to its
// instance in can, and to the person at the machine in the state it returns.
func (c *Client) explain(can *contract.Ability, s *Settings, gate error) string {
	if can.Models.State != contract.Ready {
		return InTouch
	}
	switch {
	case gate == errPower:
		can.Models = contract.Part{State: contract.Waiting, Why: contract.WhyPower}
		return gate.Error()
	case gate == ErrMemory, len(s.Models) == 0 && c.busy:
		can.Models = contract.Part{State: contract.Waiting, Why: contract.WhyBusy}
		return ErrMemory.Error()
	case gate == errRuntime:
		can.Models = contract.Part{State: contract.Getting}
	case len(s.Models) == 0 && c.more:
		can.Models = contract.Part{State: contract.Getting, Percent: 99}
	case len(s.Models) == 0 && !c.oursFail():
		// Its person keeps none of our models, and none that can be used for this.
		can.Models = contract.Part{State: contract.Declined}
		return Without
	case len(s.Models) == 0:
		// Our own models have been measured, so it is this machine that has a problem
		// with them.
		if c.reference == "" && c.Report != nil {
			c.reference = c.Report(contract.StepTest, ErrTest)
		}
		can.Models = contract.Part{State: contract.Trouble, Reference: c.reference}
		return Failing + c.reference
	}
	return InTouch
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
		// After it has told the instance, as that is what others wait for.
		defer func() {
			shutdown, stop := context.WithTimeout(context.Background(), 4*time.Second)
			defer stop()
			c.letGo(shutdown)
		}()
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
		var err error
		if c.resting {
			if err = c.idle(ctx, key, nil); err == nil {
				c.rest(false)
			}
		} else {
			err = c.once(ctx, &s, key, func(v string) { online = true; state(v) })
		}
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
		case ErrPaused:
			online = false
			c.rest(true)
			delay = beat
		case ErrGone:
			online = false
			c.rest(true)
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
