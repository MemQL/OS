package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/queue"
)

const example = `{"purpose":"interface.arrange","reference":"example:collections","messages":[{"role":"user","text":"keep current settings"}],"schema":{"type":"object","additionalProperties":false,"required":["edit"],"properties":{"edit":{"type":"string","enum":["keep","change"]}}},"size":"small","machines":"own","answerWithin":120}`

type key struct{}

func instance() (*Service, *queue.Queue, context.Context, queue.Agent) {
	a := queue.Actor{Account: "a", Person: "member"}
	q := queue.New("a", time.Now, func(actor queue.Actor) queue.Access {
		if actor == a {
			return queue.Access{Role: "user"}
		}
		return queue.Access{}
	})
	return New(q, func(ctx context.Context) queue.Actor { who, _ := ctx.Value(key{}).(queue.Actor); return who }), q, context.WithValue(context.Background(), key{}, a), queue.Agent{Account: "a", ID: "standin"}
}
func TestServiceScopeAndRefusals(t *testing.T) {
	s, q, ctx, m := instance()
	for _, tc := range []struct {
		ctx  context.Context
		body string
		want string
	}{
		{context.Background(), example, "not_allowed"},
		{ctx, example, "no_machine"},
		{ctx, `{"account":"a","person":"member"}`, "bad_schema"},
		{ctx, example + example, "bad_schema"},
		{ctx, `{"purpose":"x","purpose":"x"}`, "bad_schema"},
		{ctx, string(bytes.Repeat([]byte(" "), 65537)), "too_large"},
	} {
		b, err := s.Ask(tc.ctx, []byte(tc.body))
		if err != nil || string(b) != `{"refused":"`+tc.want+`"}` {
			t.Fatalf("%s %v", b, err)
		}
	}
	member := ctx.Value(key{}).(queue.Actor)
	q.Pair(member, m, queue.Small)
	b, err := s.Ask(ctx, []byte(example))
	var out struct{ Ticket string }
	if err != nil || json.Unmarshal(b, &out) != nil || out.Ticket == "" {
		t.Fatal(string(b), err)
	}
	if got, _ := s.Collect(ctx, out.Ticket); string(got) != `{"state":"waiting"}` {
		t.Fatal(string(got))
	}
	if err := s.Cancel(context.Background(), out.Ticket); err == nil {
		t.Fatal("cancelled by stranger")
	}
	job, ok := q.Take(m)
	if !ok || !q.Answer(m, job.Ticket, job.Attempt, []byte(`{"edit":"keep"}`)) {
		t.Fatal("answer")
	}
	if got, _ := s.Collect(ctx, out.Ticket); string(got) != `{"state":"done","reference":"example:collections","json":{"edit":"keep"}}` {
		t.Fatal(string(got))
	}
	if got, _ := s.Collect(ctx, out.Ticket); string(got) != `{"refused":"not_allowed"}` {
		t.Fatal(string(got))
	}
}
func TestWaitingFormIsBoundedAndStops(t *testing.T) {
	s, q, ctx, m := instance()
	q.Pair(ctx.Value(key{}).(queue.Actor), m, queue.Small)
	if _, err := s.Complete(ctx, []byte(example)); err == nil {
		t.Fatal("waited without deadline")
	}
	if _, ok := q.Take(m); ok {
		t.Fatal("queued without deadline")
	}
	timeout, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stop()
	if _, err := s.Complete(timeout, []byte(example)); err == nil {
		t.Fatal("deadline ignored")
	}
	if _, ok := q.Take(m); ok {
		t.Fatal("work survived cancellation")
	}
	timeout, stop = context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for timeout.Err() == nil {
			if w, ok := q.Take(m); ok {
				q.Answer(m, w.Ticket, w.Attempt, []byte(`{"edit":"change"}`))
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	b, err := s.Complete(timeout, []byte(example))
	wg.Wait()
	if err != nil || string(b) != `{"state":"done","reference":"example:collections","json":{"edit":"change"}}` {
		t.Fatal(string(b), err)
	}
}

func TestEnvelopeDoesNotAcceptCaseVariantsOrDuplicateKeys(t *testing.T) {
	s, q, ctx, m := instance()
	q.Pair(ctx.Value(key{}).(queue.Actor), m, queue.Small)
	for _, invalid := range [][]byte{
		bytes.Replace([]byte(example), []byte(`"size":"small"`), []byte(`"size":"large","Size":"small"`), 1),
		bytes.Replace([]byte(example), []byte(`"role":"user"`), []byte(`"role":"system","Role":"user"`), 1),
		bytes.Replace([]byte(example), []byte(`"purpose"`), []byte(`"Purpose"`), 1),
	} {
		if result, err := s.Ask(ctx, invalid); err != nil || string(result) != `{"refused":"bad_schema"}` {
			t.Errorf("accepted alternate key spellings %s", result)
		}
	}
}

func TestServiceRejectsNullsAndUnsafeReceiptText(t *testing.T) {
	s, q, ctx, m := instance()
	q.Pair(ctx.Value(key{}).(queue.Actor), m, queue.Small)
	for _, invalid := range [][]byte{
		bytes.Replace([]byte(example), []byte(`"answerWithin":120`), []byte(`"answerWithin":null`), 1),
		bytes.Replace([]byte(example), []byte(`"answerWithin":120`), []byte(`"exact":null`), 1),
		bytes.Replace([]byte(example), []byte(`"interface.arrange"`), []byte(`"private prompt\ntext"`), 1),
		bytes.Replace([]byte(example), []byte(`"example:collections"`), []byte(`"   "`), 1),
	} {
		if got, err := s.Ask(ctx, invalid); err != nil || string(got) != `{"refused":"bad_schema"}` {
			t.Errorf("accepted invalid envelope %s", got)
		}
	}
}
