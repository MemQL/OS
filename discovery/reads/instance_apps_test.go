package reads

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/license"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/discovery/ownersfile"
	"github.com/MemQL/OS/internal/exporting"
	"github.com/MemQL/OS/internal/licensetest"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// twoBundles registers a bundle of two apps and one of a single app.
func twoBundles(t *testing.T) {
	t.Helper()
	for _, app := range []string{"parcels", "stamps", "letters"} {
		auth.RegisterPermissions(app, auth.Licensed, auth.Permission{ID: "see", Says: "See " + app, For: auth.ForTeam, Money: auth.NotMoney,
			Opens: []auth.VerbResource{{Verb: "read", Resource: "app:" + app}}})
		t.Cleanup(func() { auth.UnregisterPermissions(app) })
	}
	auth.RegisterBundle("parcels", "parcels", "stamps")
	auth.RegisterBundle("letters", "letters")
	t.Cleanup(func() { auth.UnregisterBundle("parcels"); auth.UnregisterBundle("letters") })
}

// signed is a license that this instance has read, with these stages.
func signed(t *testing.T, stages ...license.Stage) license.License {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	l, err := license.Read(license.Sign(license.Key{Name: "k", Private: private},
		license.License{Licensor: "licensor", Instance: "here", Number: 1, Zone: "America/Puerto_Rico", Stages: stages}), license.Keys{"k": public}, "here")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func one(t *testing.T, list []bundle, id string) bundle {
	t.Helper()
	at := slices.IndexFunc(list, func(b bundle) bool { return b.ID == id })
	if at < 0 {
		t.Fatalf("%s is not among %+v", id, list)
	}
	return list[at]
}

func TestWhatTheInstanceHasGoesByItsLicense(t *testing.T) {
	twoBundles(t)
	noon := time.Date(2027, 3, 10, 16, 0, 0, 0, time.UTC)
	fetched := memql.LicenseCheck{Outcome: memql.LicenseFetched, At: noon, FetchedAt: noon}

	all := instanceApps(license.License{}, memql.LicenseCheck{}, false, noon)
	if all.ByLicense || all.Fetch != nil || one(t, all.Apps, "parcels").State != stateOn || one(t, all.Apps, "parcels").Next != nil {
		t.Errorf("without a licensor: %+v", all)
	}

	names := licensetest.Names(t, "parcels")
	l := signed(t, license.Stage{From: "2027-01-01", Apps: []string{"parcels", "kites"}}, license.Stage{From: "2027-04-01", Apps: []string{"parcels"}},
		license.Stage{From: "2027-05-01", Apps: []string{"letters"}})
	is := instanceApps(l, fetched, true, noon)
	parcels, letters := one(t, is.Apps, "parcels"), one(t, is.Apps, "letters")
	if !is.ByLicense || is.TimeZone != "America/Puerto_Rico" || parcels.State != stateOn || letters.State != stateOff || letters.Had {
		t.Errorf("%+v", is)
	}
	// The next stage changes nothing of this one, the one after it does.
	if parcels.Next == nil || *parcels.Next != (change{State: stateOff, From: "2027-05-01"}) || letters.Next == nil || *letters.Next != (change{State: stateOn, From: "2027-05-01"}) {
		t.Errorf("next: %+v and %+v", parcels.Next, letters.Next)
	}
	if len(parcels.With) != 1 || parcels.With[0].App != "stamps" || len(letters.With) != 0 {
		t.Errorf("what is in them: %+v and %+v", parcels.With, letters.With)
	}
	if !slices.Equal(is.Unknown, []string{"kites"}) {
		t.Errorf("names that open nothing here: %q", is.Unknown)
	}
	if is.Fetch == nil || !is.Fetch.Went || is.Fetch.At != "2027-03-10T16:00:00Z" || is.Fetch.Worked != is.Fetch.At {
		t.Errorf("the fetch: %+v", is.Fetch)
	}

	// The door's own test reads this answer.
	data, err := json.Marshal(is)
	if file, unread := os.ReadFile("../testdata/assistant/instanceApps.json"); err != nil || unread != nil || strings.TrimSpace(string(file)) != string(data) {
		t.Errorf("%v, %v; the answer is\n%s", err, unread, data)
	}

	names.Change("letters")
	if b := one(t, instanceApps(l, fetched, true, time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)).Apps, "parcels"); b.State != stateOff || !b.Had || b.Next != nil {
		t.Errorf("after the last stage began: %+v", b)
	}
	names.Undecided()
	if b := one(t, instanceApps(license.License{}, memql.LicenseCheck{}, false, noon).Apps, "parcels"); b.State != stateUnknown || b.Next != nil {
		t.Errorf("before the first license: %+v", b)
	}
}

// Every way a fetch can go has words, and only one of them went well.
func TestHowTheFetchWentIsSaid(t *testing.T) {
	licensetest.Names(t)
	for _, outcome := range []string{"", memql.LicenseFetched, memql.LicenseUnreachable, memql.LicenseRefused, memql.LicenseUnreadable, memql.LicenseOlder} {
		f := instanceApps(license.License{}, memql.LicenseCheck{Outcome: outcome}, false, time.Now()).Fetch
		if f == nil || f.Says == "" || f.Went != (outcome == memql.LicenseFetched) {
			t.Errorf("%q: %+v", outcome, f)
		}
	}
	if f := instanceApps(license.License{}, memql.LicenseCheck{Outcome: "new"}, false, time.Now()).Fetch; f.Says == "" || f.Went {
		t.Errorf("a way that is not known: %+v", f)
	}
}

func TestTheOwnerAndManagersReadWhatTheInstanceHas(t *testing.T) {
	twoBundles(t)
	discoverytest.BothWays(t, func(t *testing.T) {
		e := discoverytest.Instance(t, auth.RoleOwner, false, "", slices.Concat(discoverytest.OnTheTeam("manages", auth.PlaceManager), discoverytest.OnTheTeam("member", auth.PlaceMember))...)
		discoverytest.Plugin(t, e, PluginName)
		calls := map[string]struct {
			ctx  context.Context
			sees bool
		}{
			"the Owner":            {discoverytest.CallIn(auth.RoleOwner, "self", nil), true},
			"the Owner's agent":    {discoverytest.AssistantIn(auth.RoleOwner, "self"), true},
			"a badge of the Owner": {discoverytest.CallIn(auth.RoleOwner, "self", map[string]any{"class": "badge"}), false},
		}
		if auth.PlacesDecide() {
			calls["the Manager"] = struct {
				ctx  context.Context
				sees bool
			}{discoverytest.CallOf("manages", auth.RoleManager, "self", nil), true}
			calls["a member"] = struct {
				ctx  context.Context
				sees bool
			}{discoverytest.CallOf("member", auth.RoleMember, "self", nil), false}
		}
		for who, c := range calls {
			row, err := discoverytest.Builtin(c.ctx, e, "instanceApps", nil)
			if c.sees != (err == nil) || !c.sees && !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%s: %v, %v", who, row, err)
			}
			if c.sees && len(row["apps"].([]any)) != 2 {
				t.Errorf("%s reads %v", who, row)
			}
			// Only the Owner gets the records as a file, and in their own session. They hear what is never in it.
			if is, has := row["download"].(map[string]any); has != (who == "the Owner") {
				t.Errorf("%s may download: %v", who, row["download"])
			} else if has && (is["path"] != ownersfile.Path || !slices.Contains(is["says"].([]any), any(exporting.NothingPersonal)) || !slices.Contains(is["says"].([]any), any(exporting.NoUploads))) {
				t.Errorf("the Owner reads %v", is)
			}
			answer, err := discovery.Read(c.ctx, e, "myApps", nil)
			if offered := slices.ContainsFunc(answer.Apps, func(a discovery.Summary) bool { return a.ID == "settings" }); offered != c.sees {
				t.Errorf("%s is offered it: %v, %v", who, offered, err)
			}
		}
		_, err := discoverytest.Builtin(discoverytest.CallIn(auth.RoleOwner, "self", nil), e, "instanceApps", map[string]any{"app": "letters"})
		if err == nil {
			t.Error("an input that it does not take is taken")
		}
	})
}

// What an agent provider is told of the answer is all of it, by the names that it has.
func TestTheDoorOffersEverythingOfTheAnswer(t *testing.T) {
	data, err := json.Marshal(answer{})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, mark := range discovery.Marks() {
		if mark.Operation != "instanceApps" {
			continue
		}
		for _, f := range mark.Offered.Read.Fields {
			if _, ok := fields[f.Name]; !ok {
				t.Errorf("%s is no field of the answer", f.Name)
			}
			delete(fields, f.Name)
		}
		if len(fields) > 0 {
			t.Errorf("nobody is told of %v", fields)
		}
		return
	}
	t.Error("instanceApps is not offered")
}

// A license changes on its day by the database's clock, and what comes next is told by that too.
func TestTheClockIsThatOfTheDatabase(t *testing.T) {
	at := time.Date(2031, 4, 5, 6, 7, 8, 0, time.UTC)
	db := bun.NewDB(sql.OpenDB(clock{at}), pgdialect.New())
	if now, err := clockOf(func() *bun.DB { return db })(t.Context()); err != nil || !now.Equal(at) {
		t.Errorf("%v, %v", now, err)
	}
	for _, open := range []func() *bun.DB{nil, func() *bun.DB { return nil }} {
		if _, err := clockOf(open)(t.Context()); err == nil {
			t.Error("a node without a database tells the time")
		}
	}
}

// clock is a database that knows what time it is, and nothing else.
type clock struct{ at time.Time }

func (c clock) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (clock) Driver() driver.Driver                          { return nil }
func (clock) Close() error                                   { return nil }
func (clock) Prepare(string) (driver.Stmt, error)            { return nil, errors.New("not used") }
func (clock) Begin() (driver.Tx, error)                      { return nil, errors.New("not used") }
func (c clock) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if query != "SELECT clock_timestamp()" {
		return nil, errors.New("not used")
	}
	return &tick{at: c.at}, nil
}

type tick struct {
	at   time.Time
	told bool
}

func (*tick) Columns() []string { return []string{"now"} }
func (*tick) Close() error      { return nil }
func (t *tick) Next(to []driver.Value) error {
	if t.told {
		return io.EOF
	}
	t.told, to[0] = true, t.at
	return nil
}
