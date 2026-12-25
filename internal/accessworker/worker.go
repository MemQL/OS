// Package accessworker sets and removes the wholesale tag on a store's customers,
// for the checks of buyers' access that wait on the instance (wholesale/access).
// It runs in a container of its own: the only one the store's credential is
// mounted into, with no session at the API and no database configuration.
package accessworker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	commerce "github.com/MemQL/OS/commerceapp"
	"github.com/MemQL/OS/internal/commercecli"
	"github.com/MemQL/OS/wholesale/access"
)

// Credentials is where the app credential pair of the store is mounted.
const Credentials = "/etc/wholesale/credentials"

// Settings are what the operator gives the worker.
type Settings struct {
	Credentials, Dir string
	Pin              access.Pin
	// Live says the shop is a live one. Without it only a development shop is
	// changed.
	Live bool
	Now  func() time.Time
}

// Main runs a pass every half a minute for as long as the container does. It says
// how many checks it did and what stopped it, never whose.
func Main() {
	pin, ok := access.ParsePin(os.Getenv("MEMQL_WHOLESALE_STORE"))
	if !ok {
		fmt.Fprintln(os.Stderr, "Set MEMQL_WHOLESALE_STORE to ACCOUNT/STORE/SHOP.myshopify.com.")
		os.Exit(1)
	}
	s := Settings{Credentials: Credentials, Dir: os.Getenv("MEMQL_WHOLESALE_ACCESS_DIR"), Pin: pin,
		Live: os.Getenv("MEMQL_WHOLESALE_LIVE_SHOP") == "on", Now: time.Now}
	// No token is asked for while nothing waits, so a wrong set-up is looked for
	// once here: it would otherwise show at the first approval.
	if err := s.Check(context.Background(), nil); err != nil {
		fmt.Fprintln(os.Stderr, "Checks of buyers' access cannot be done:", err)
	}
	for {
		done, err := s.Pass(context.Background(), nil)
		if done > 0 {
			fmt.Printf("%d checks of buyers' access done.\n", done)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "Checks of buyers' access wait:", err)
		}
		time.Sleep(rest(err))
	}
}

// half is how long the worker rests between passes.
const half = 30 * time.Second

// rest is how long to wait after a pass: longer when the store asked for it, up
// to an hour.
func rest(err error) time.Duration {
	var slow commerce.Throttled
	if errors.As(err, &slow) {
		return min(max(slow.Wait, half), time.Hour)
	}
	return half
}

// Check reaches the store as a pass would and changes nothing.
func (s Settings) Check(ctx context.Context, rt http.RoundTripper) error {
	if err := access.Open(s.Dir); err != nil {
		return err
	}
	_, err := s.open(ctx, rt)
	return err
}

// Pass does the checks that wait and have no result yet, in their order. One that
// could not be judged gets none, stays, and is tried again: doing one twice
// changes nothing more in the store.
func (s Settings) Pass(ctx context.Context, rt http.RoundTripper) (done int, err error) {
	if err := access.Open(s.Dir); err != nil {
		return 0, err
	}
	work, err := access.LoadWork(s.Dir, s.Pin, s.Now())
	if err != nil {
		return 0, err
	}
	kept, err := access.LoadDone(s.Dir, s.Pin)
	if err != nil {
		return 0, err
	}
	// What the instance no longer asks about it has recorded, or has no use for.
	results := slices.DeleteFunc(slices.Clone(kept.Results), func(r access.Result) bool { return !asked(work, r) })
	if len(results) != len(kept.Results) {
		if err := access.SaveDone(s.Dir, access.Done{Pin: s.Pin.String(), Results: results}); err != nil {
			return 0, err
		}
	}
	var at *shop
	for _, check := range work.Checks {
		if slices.ContainsFunc(results, func(r access.Result) bool { return r.Position == check.Position && r.Change == check.Change }) {
			continue
		}
		if at == nil { // no token is asked for while nothing waits
			if at, err = s.open(ctx, rt); err != nil {
				return done, err
			}
		}
		// Somebody may have decided again since the pass began.
		now, loaded := access.LoadWork(s.Dir, s.Pin, s.Now())
		if loaded != nil {
			return done, loaded
		}
		if !slices.Contains(now.Checks, check) {
			continue
		}
		result, missed := at.do(ctx, check)
		if errors.Is(missed, commerce.ErrDenied) {
			// A final answer: recorded, so that a person sees the check failed.
			result, missed = access.Result{Position: check.Position, Change: check.Change, Fault: access.FaultDenied}, nil
		}
		if errors.As(missed, new(commerce.Throttled)) {
			return done, missed // every other check would be told the same
		}
		if missed != nil {
			err = missed
			continue
		}
		results = append(results, result)
		if err := access.SaveDone(s.Dir, access.Done{Pin: s.Pin.String(), Results: results}); err != nil {
			return done, err
		}
		done++
	}
	return done, err
}

func asked(w access.Work, r access.Result) bool {
	return slices.ContainsFunc(w.Checks, func(c access.Check) bool { return c.Position == r.Position && c.Change == r.Change })
}

// allowed takes a grant for customers alone, and only one that may write them.
func allowed(scope string) bool {
	names := strings.Split(scope, ",")
	return slices.Contains(names, "write_customers") &&
		!slices.ContainsFunc(names, func(s string) bool { return s != "write_customers" && s != "read_customers" })
}

// shop is the one store, once it was seen to be the one that is meant.
type shop struct {
	ask func(ctx context.Context, query string, vars map[string]any, dest any) error
}

func (s Settings) open(ctx context.Context, rt http.RoundTripper) (*shop, error) {
	raw, err := os.ReadFile(s.Credentials)
	if err != nil {
		return nil, errors.New("the store's credential cannot be read")
	}
	defer clear(raw)
	token, err := commercecli.Exchange(ctx, rt, s.Pin.Domain, raw, allowed)
	if err != nil {
		return nil, errors.New("the store gave no token for customers alone: check the credential and its write_customers scope")
	}
	binding := s.Pin.Binding
	binding.Development = !s.Live
	ask, err := commerce.Connect(ctx, rt, binding, token)
	if errors.As(err, new(commerce.Throttled)) {
		return nil, err
	}
	if err != nil {
		return nil, errors.New("the store did not answer as the one that is configured. A live shop needs MEMQL_WHOLESALE_LIVE_SHOP=on, and a development shop needs it off")
	}
	return &shop{ask}, nil
}

type customer struct {
	ID                  string
	VerifiedEmail       bool
	Tags                []string
	DefaultEmailAddress *struct{ EmailAddress string }
}

func (c *customer) tagged() bool {
	return slices.ContainsFunc(c.Tags, func(tag string) bool { return strings.EqualFold(strings.TrimSpace(tag), access.Tag) })
}

const customerFields = `{id verifiedEmail tags defaultEmailAddress{emailAddress}}`

var errUnclear = errors.New("the store's answer about a customer is not clear")

func (s *shop) byID(ctx context.Context, id string) (*customer, error) {
	var got struct{ Customer *customer }
	if err := s.ask(ctx, `query WholesaleBuyer($id:ID!) {customer(id:$id)`+customerFields+`}`, map[string]any{"id": id}, &got); err != nil {
		return nil, err
	}
	if got.Customer != nil && got.Customer.ID != id {
		return nil, errUnclear
	}
	return got.Customer, nil
}

// byEmail is the customer at exactly this address, or nil.
func (s *shop) byEmail(ctx context.Context, email string) (*customer, error) {
	var got struct{ CustomerByIdentifier *customer }
	err := s.ask(ctx, `query WholesaleBuyerAt($at:CustomerIdentifierInput!) {customerByIdentifier(identifier:$at)`+customerFields+`}`,
		map[string]any{"at": map[string]any{"emailAddress": email}}, &got)
	if err != nil || got.CustomerByIdentifier == nil {
		return nil, err
	}
	c := got.CustomerByIdentifier
	if !access.Customer(c.ID) || c.DefaultEmailAddress == nil || !strings.EqualFold(c.DefaultEmailAddress.EmailAddress, email) {
		return nil, errUnclear
	}
	return c, nil
}

type (
	refusal  struct{ Message string }
	refusals []refusal
)

// do brings the store to what a check asks for and reads it back. An error is an
// answer that settles nothing.
func (s *shop) do(ctx context.Context, check access.Check) (access.Result, error) {
	result := access.Result{Position: check.Position, Change: check.Change}
	fails := func(c *customer, fault string) (access.Result, error) {
		if result.Fault = fault; c != nil {
			result.Customer = c.ID
		}
		return result, nil
	}
	var c *customer
	var err error
	if check.Customer != "" {
		if c, err = s.byID(ctx, check.Customer); err == nil && c == nil && check.Change == access.Remove {
			c, err = s.byEmail(ctx, check.Email) // it was merged into another, or deleted
		}
	} else {
		c, err = s.byEmail(ctx, check.Email)
	}
	if err != nil {
		return result, err
	}
	if check.Change == access.Remove {
		if c == nil {
			return result, nil // nobody has it
		}
		if c.tagged() {
			var got struct{ TagsRemove struct{ UserErrors refusals } }
			if err := s.ask(ctx, `mutation WholesaleEnd($id:ID!,$tags:[String!]!) {tagsRemove(id:$id,tags:$tags){userErrors{message}}}`,
				map[string]any{"id": c.ID, "tags": []string{access.Tag}}, &got); err != nil {
				return result, err
			}
			if len(got.TagsRemove.UserErrors) > 0 {
				return fails(c, access.FaultTag)
			}
			after, err := s.byID(ctx, c.ID)
			if err != nil {
				return result, err
			}
			if after != nil && after.tagged() {
				return result, errUnclear
			}
		}
		result.Customer = c.ID
		return result, nil
	}
	if check.Change != access.Grant {
		return result, errUnclear
	}
	if c == nil {
		// A buyer who never signed in has no customer. One made here belongs to
		// whoever proves the address when they sign in.
		var got struct {
			CustomerCreate struct {
				Customer   *struct{ ID string }
				UserErrors refusals
			}
		}
		if err := s.ask(ctx, `mutation WholesaleNewBuyer($input:CustomerInput!) {customerCreate(input:$input){customer{id} userErrors{message}}}`,
			map[string]any{"input": map[string]any{"email": check.Email}}, &got); err != nil {
			return result, err
		}
		if c, err = s.byEmail(ctx, check.Email); err != nil { // one that signed up at the same moment is as good
			return result, err
		}
		// "Taken" says the customer is there and not shown yet: the next pass finds
		// it, so it is no refusal.
		taken := slices.ContainsFunc(got.CustomerCreate.UserErrors, func(e refusal) bool { return strings.Contains(strings.ToLower(e.Message), "taken") })
		if c == nil && len(got.CustomerCreate.UserErrors) > 0 && !taken {
			return fails(nil, access.FaultCustomer)
		}
		if c == nil {
			return result, errUnclear
		}
	}
	// Anybody can open an account at an address that is not theirs. It is worth
	// nothing until they prove it.
	if !c.VerifiedEmail {
		return fails(c, access.FaultUnverified)
	}
	if !c.tagged() {
		var got struct{ TagsAdd struct{ UserErrors refusals } }
		if err := s.ask(ctx, `mutation WholesaleBegin($id:ID!,$tags:[String!]!) {tagsAdd(id:$id,tags:$tags){userErrors{message}}}`,
			map[string]any{"id": c.ID, "tags": []string{access.Tag}}, &got); err != nil {
			return result, err
		}
		if len(got.TagsAdd.UserErrors) > 0 {
			return fails(c, access.FaultTag)
		}
		after, err := s.byID(ctx, c.ID)
		if err != nil {
			return result, err
		}
		if after == nil || !after.tagged() || !after.VerifiedEmail {
			return result, errUnclear
		}
	}
	result.Customer = c.ID
	return result, nil
}
