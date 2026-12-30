// Package discoverytest is an instance for tests that ask the real catalogue
// what a person, or their assistant, is told: the engine with its DSL over a
// stand-in for the database. Only tests import it.
package discoverytest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/language/ast"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"google.golang.org/grpc/codes"
)

// Person is the bare id of the instance's one person, and Client the bare id of
// its client account. The instance's own account is "self".
const (
	Person = "u1"
	Client = "c1"
)

// Viewer is the role that may only look.
const Viewer = auth.Role("viewer")

// Row is a record of the instance: its kind, its bare id and its fields.
type Row struct {
	Kind, ID string
	Fields   map[string]any
}

// WhenRead is a field without a value. It is called each time its record is
// read, so that something can happen between two questions.
type WhenRead func()

func (f WhenRead) MarshalJSON() ([]byte, error) {
	f()
	return []byte("null"), nil
}

// onePerson is a database of the instance's account, one client account and one
// person who is in both. The engine asks for rows by their kind, by their id or
// by both, or by the person that they name, and of the rest of its conditions
// nothing is judged here. When it asks
// whose an address is, it gets everybody's and compares them itself.
type onePerson struct {
	rows []Row
	// ownership is the stored state of who owns the instance, or "" when the
	// database cannot give it.
	ownership string
}

func (d onePerson) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (onePerson) Driver() driver.Driver                          { return nil }
func (d onePerson) Prepare(query string) (driver.Stmt, error)    { return rowQuery{d, query}, nil }
func (onePerson) Close() error                                   { return nil }
func (onePerson) Begin() (driver.Tx, error)                      { return noWrites{}, nil }

type noWrites struct{}

func (noWrites) Commit() error   { return nil }
func (noWrites) Rollback() error { return nil }

type rowQuery struct {
	onePerson
	query string
}

var (
	columnAsked = regexp.MustCompile(`"mn"\."(\w+)"`)
	kindAsked   = regexp.MustCompile(`concept"? (?:=|IN) \(?'([^']+)'`)
	personAsked = regexp.MustCompile(`payload->>'userId' IN \(([^)]*)\)`)
	idsAsked    = regexp.MustCompile(`\b(?:id IN|id = ANY|memql_latest_node)\s*\(([^)]*)\)`)
)

func (rowQuery) NumInput() int { return -1 }

// Exec takes the lock that a read of ownership asks for.
func (rowQuery) Exec([]driver.Value) (driver.Result, error) { return driver.RowsAffected(0), nil }

// QueryContext answers a query, unless this read of the call is to fail.
func (q rowQuery) QueryContext(ctx context.Context, _ []driver.NamedValue) (driver.Rows, error) {
	if fails, ok := ctx.Value(readKey{}).(func() error); ok {
		if err := fails(); err != nil {
			return nil, err
		}
	}
	return q.Query(nil)
}

func (q rowQuery) Query([]driver.Value) (driver.Rows, error) {
	if strings.Contains(q.query, "FROM identity_ownership") {
		if q.ownership == "" {
			return nil, errors.New("the ownership state is gone")
		}
		return &fakeRows{[]string{"state"}, [][]driver.Value{{[]byte(q.ownership)}}}, nil
	}
	if strings.HasPrefix(q.query, "WITH theirs AS (") { // the addresses that settings are searched for
		return &fakeRows{columns: []string{"address"}}, nil
	}
	rows := &fakeRows{}
	asked, _, _ := strings.Cut(q.query, " FROM ")
	if strings.Contains(asked, " AS address") {
		rows.columns = []string{"id", "address", "active", "suspended"}
		for _, row := range q.rows {
			if address, ok := row.Fields["primaryEmail"].(string); ok && row.Kind == "v1:identity:user" {
				rows.left = append(rows.left, []driver.Value{row.Kind + ":" + row.ID, address, row.Fields["active"] == true, row.Fields["suspendedAt"] != nil})
			}
		}
		return rows, nil
	}
	for _, column := range columnAsked.FindAllStringSubmatch(asked, -1) {
		rows.columns = append(rows.columns, column[1])
	}
	if rows.columns == nil {
		rows.columns = []string{"id", "createdAt", "createdBy", "concept", "type", "schema", "payload", "metadata", "provenance"}
	}
	for _, part := range strings.Split(q.query, ") UNION ALL (") {
		if err := q.find(part, rows); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// find adds what one part of a query asks for.
func (q rowQuery) find(part string, rows *fakeRows) error {
	kind, ids, person := kindAsked.FindStringSubmatch(part), idsAsked.FindStringSubmatch(part), personAsked.FindStringSubmatch(part)
	if kind == nil && ids == nil {
		return nil
	}
	// The roles that somebody has are asked for by the records that name them. All of them are
	// answered: which are theirs is for whoever asked to find.
	if strings.Contains(part, "id IN (SELECT ") {
		ids, person = nil, nil
	}
	for _, row := range q.rows {
		id := row.Kind + ":" + row.ID
		if kind != nil && kind[1] != row.Kind || ids != nil && !strings.Contains(strings.ReplaceAll(ids[1], `"`, "'"), "'"+id+"'") ||
			person != nil && !strings.Contains(person[1], fmt.Sprintf("'%s'", row.Fields["userId"])) {
			continue
		}
		payload, err := json.Marshal(row.Fields)
		if err != nil {
			return err
		}
		all := map[string]driver.Value{"id": id, "createdAt": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "createdBy": "test", "concept": row.Kind, "type": "object",
			"schema": []byte("{}"), "payload": payload, "metadata": []byte("{}"), "provenance": []byte(`{"kind":"system","name":"test"}`)}
		var values []driver.Value
		for _, column := range rows.columns {
			values = append(values, all[column])
		}
		rows.left = append(rows.left, values)
	}
	return nil
}

type fakeRows struct {
	columns []string
	left    [][]driver.Value
}

func (r *fakeRows) Columns() []string { return r.columns }
func (*fakeRows) Close() error        { return nil }
func (r *fakeRows) Next(out []driver.Value) error {
	if len(r.left) == 0 {
		return io.EOF
	}
	copy(out, r.left[0])
	r.left = r.left[1:]
	return nil
}

// Instance loads the engine over an instance whose one person has role. The
// roles there are, and what each may do, are those every instance starts with.
// With split the two owner roles are kept apart, so that the person has
// something to do about ownership. ownership is the stored state of that, or
// "" when the database cannot give it. more are further records of the instance,
// each in the place of the one that has its kind and id.
func Instance(t *testing.T, role auth.Role, split bool, ownership string, more ...Row) *memql.MemQLEngine {
	t.Helper()
	t.Setenv("MEMQL_DATABASE_DSN", "")
	t.Setenv("MEMQL_DSL_PATH", "")
	t.Setenv("MEMQL_DSL_ALLOW_SKIPS", "")
	const user = "v1:identity:user:" + Person
	var rows []Row
	add := func(kind, id string, fields map[string]any) {
		rows = append(slices.DeleteFunc(rows, func(r Row) bool { return r.Kind == kind && r.ID == id }), Row{kind, id, atTheirPlace(kind, fields)})
	}
	add("v1:identity:user", Person, map[string]any{"role": role, "active": true, "displayName": "A Person", "primaryEmail": "person@example.test"})
	source, err := fs.ReadFile(dsl.Tree(), "rbac/seeds.memql")
	if err != nil {
		t.Fatal(err)
	}
	seeds, err := parser.ParseFile(string(source))
	if err != nil {
		t.Fatal(err)
	}
	for _, definition := range seeds.Definitions {
		seed, ok := definition.(*parser.SeedDecl)
		if !ok {
			continue
		}
		fields := map[string]any{}
		for name, v := range seed.Body.Fields {
			fields[name] = map[ast.SeedValueKind]any{ast.SeedValueString: v.String, ast.SeedValueInt: v.Int, ast.SeedValueBool: v.Bool, ast.SeedValueStringArray: v.StringArray}[v.Kind]
		}
		add("v1:rbac:"+seed.SignatureConcept, seed.Name, fields)
		// The domain discovery opens the interface to every role. Its package
		// imports the catalogue, whose own tests use this one, so it is not
		// linked here.
		if seed.SignatureConcept == "role" {
			add("v1:rbac:capability", seed.Name+"-app", map[string]any{"roleSlug": fields["slug"], "verb": "read", "resourceType": "app:interface"})
		}
	}
	for _, account := range []string{"self", Client} {
		add("v1:accounts:account", account, map[string]any{"name": account, "status": "active", "ownerUserId": user,
			"separateOwnership": split && account == "self", "allowedApps": []string{"app:interface"}})
		add("v1:identity:group", "acct-"+account, map[string]any{"name": account, "kind": "account", "accountId": account, "status": "active"})
		add("v1:identity:groupMembership", "acct-"+account+"-"+Person, map[string]any{"groupId": "acct-" + account, "userId": user, "status": "active", "accountId": account})
	}
	for _, row := range more {
		add(row.Kind, row.ID, row.Fields)
	}
	db := bun.NewDB(sql.OpenDB(onePerson{rows: rows, ownership: ownership}), pgdialect.New())
	t.Cleanup(func() { db.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, skips, err := memql.LoadUnifiedConceptsWithSkips(logger); err != nil || len(skips) > 0 {
		t.Fatal("the DSL", err, skips)
	}
	e, err := memql.New(db)
	if err != nil {
		t.Fatal(err)
	}
	e.Logger = logger
	if err := e.Init(nodes.DefaultRegistry()); err != nil {
		t.Fatal(err)
	}
	// What a node does as it starts: it reads what each role may do.
	grants, members, standings := auth.InstalledGrantSource(), auth.InstalledMembershipSource(), auth.InstalledStandingSource()
	if err := e.ReloadCapabilityCatalog(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.InstallGrantResolution()
	t.Cleanup(func() {
		auth.SetCapabilityCatalog(nil)
		auth.SetGrantSource(grants)
		auth.SetMembershipSource(members)
		auth.SetStandingSource(standings)
	})
	return e
}

// Plugin gives the instance the operations of a plug-in that is linked into the test, as a
// node does when it starts.
func Plugin(t *testing.T, e *memql.MemQLEngine, name string) {
	t.Helper()
	for _, plugin := range memql.RegisteredPlugins() {
		if plugin.Name != name {
			continue
		}
		provider, err := plugin.Factory(memql.PluginContext{Engine: e})
		if err == nil {
			err = e.RegisterIntegration(provider)
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("no plug-in %q is linked into this test", name)
}

// Builtin runs one of the instance's operations as the Engine does for whoever calls it,
// and returns its one row.
func Builtin(ctx context.Context, e *memql.MemQLEngine, name string, args map[string]any) (row map[string]any, err error) {
	text, err := parser.RenderCall("builtin "+name, args)
	if err != nil {
		return nil, err
	}
	err = Told(ctx, func(ctx context.Context) error {
		result, err := e.Execute(ctx, text)
		if err != nil {
			return err
		}
		if rows := memql.MaterializeRows(result.OutputPayload()); len(rows) == 1 {
			row = rows[0]
			return nil
		}
		return errors.New("not one row")
	})
	return row, err
}

type readKey struct{}

var errLost = errors.New("this read failed")

// toldOfTheFailure is whether err is the failure of the lost read: the error
// itself, or an answer to try again, the engine's or ours, which has it in its words.
func toldOfTheFailure(err error) bool {
	var unread *memql.BuiltinRefusal
	return errors.Is(err, errLost) || TriesAgain(err) && strings.Contains(err.Error(), errLost.Error()) ||
		errors.As(err, &unread) && codes.Code(unread.Status) == codes.Unavailable && strings.Contains(unread.Sentence, errLost.Error())
}

// TriesAgain is whether the Engine tells whoever is answered err, an assistant
// too, to try again. To an assistant it says so of one kind of error only, and not
// of one that it answered the handler itself with (assistantFailure).
func TriesAgain(err error) bool {
	var unread *verifier.StandingUnavailableError
	return errors.As(memql.OwnError(err), &unread)
}

// Told is what the Engine tells whoever makes a call. Where it heard on the call of
// a read that failed, nobody is refused for a right: they are told of that failure.
func Told(ctx context.Context, call func(context.Context) error) error {
	ctx, heard := auth.ContextWithReadFailures(ctx)
	err := call(ctx)
	if errors.Is(err, memql.ErrCapabilityNotHeld) && heard.Err() != nil {
		return heard.Err()
	}
	return err
}

// NeverRefused asks for somebody who may have what is asked for: once with
// nothing in the way, and then twice for each read that this took. The first time
// the call is out of time at that read, and nothing more is answered. The second
// time that read alone fails, with time left. The test fails when they are refused
// or are answered as if everything had been read. Out of time they have to be told
// that. With time left they have to be told that very failure, whoever made the
// read: the place itself, or the engine, which goes on without it and notes it on
// the call, or answers that the caller is to try again.
func NeverRefused(t *testing.T, what string, call context.Context, ask func(context.Context) error) {
	t.Helper()
	// try has the call's reads fail as fails says of each, by its number.
	try := func(call context.Context, fails func(read int64) error) (int64, error) {
		var reads atomic.Int64
		err := ask(context.WithValue(call, readKey{}, func() error { return fails(reads.Add(1)) }))
		return reads.Load(), err
	}
	reads, err := try(call, func(int64) error { return nil })
	if err != nil || reads == 0 {
		t.Fatalf("%s: %v after %d reads", what, err, reads)
	}
	for at := int64(1); at <= reads; at++ {
		ctx, stop := context.WithCancel(call)
		_, err := try(ctx, func(read int64) error {
			if read != at {
				return nil
			}
			stop()
			return context.DeadlineExceeded
		})
		stop()
		ended := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
		if !ended || errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s, with the time up at read %d: %v", what, at, err)
		}
		_, err = try(call, func(read int64) error {
			if read != at {
				return nil
			}
			return errLost
		})
		if !toldOfTheFailure(err) {
			t.Errorf("%s, with read %d lost: %v", what, at, err)
		}
	}
}

// LosingRead is call with one of its reads lost, by its number, and whether that read
// has been asked for. Nothing else fails, and no time runs out.
func LosingRead(call context.Context, number int64) (ctx context.Context, lost func() bool) {
	var reads atomic.Int64
	return context.WithValue(call, readKey{}, func() error {
		if reads.Add(1) == number {
			return errLost
		}
		return nil
	}), func() bool { return reads.Load() >= number }
}

// CallIn is the person's own call in an account, and AssistantIn the call of
// their assistant connected to it.
func CallIn(role auth.Role, account string, claims map[string]any) context.Context {
	return CallOf(Person, role, account, claims)
}

// placeFor is the role that somebody acts with who had this one: where places decide a Developer
// and an Admin are Managers.
func placeFor(role auth.Role) auth.Role {
	if auth.PlacesDecide() && (role == auth.RoleDeveloper || role == auth.RoleAdmin) {
		return auth.RoleManager
	}
	return role
}

// atTheirPlace is a person's record with the place that goes with the role in it, unless the record
// names one. Any other record is as it was.
func atTheirPlace(kind string, fields map[string]any) map[string]any {
	role, named := fmt.Sprint(fields["role"]), fields["place"]
	if kind != "v1:identity:user" || named != nil || placeFor(auth.Role(role)) == auth.Role(role) {
		return fields
	}
	fields = maps.Clone(fields)
	fields["place"] = string(auth.PlaceManager)
	return fields
}

// CallOf is CallIn of somebody else, whose record is among the further ones of the instance.
func CallOf(user string, role auth.Role, account string, claims map[string]any) context.Context {
	role = placeFor(role)
	all := map[string]any{"sub": user, "sid": "s1"}
	for name, value := range claims {
		all[name] = value
	}
	ctx := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), all), &auth.AccessContext{UserId: user, Role: role})
	return auth.ContextWithSessionAccount(ctx, user, auth.SessionAccount{Account: account, SetBy: auth.SessionAccountConnection})
}

// OnTheTeam are the records of somebody on the team where places decide, by their id: at a
// place, with these permissions ticked.
func OnTheTeam(id string, place auth.Place, permissions ...string) []Row {
	rows := []Row{{Kind: "v1:identity:user", ID: id, Fields: map[string]any{"role": "viewer", "place": string(place), "active": true, "displayName": id, "primaryEmail": id + "@example.test"}},
		{Kind: "v1:identity:groupMembership", ID: "acct-self-" + id, Fields: map[string]any{"groupId": "acct-self", "userId": "v1:identity:user:" + id, "status": "active", "accountId": "self"}}}
	return append(rows, Ticked(id, permissions...)...)
}

// Ticked are the records of these permissions of somebody. They say nothing where roles decide.
func Ticked(id string, permissions ...string) (rows []Row) {
	for _, permission := range permissions {
		rows = append(rows, Row{Kind: "v1:rbac:tick", ID: id + "-" + strings.ReplaceAll(permission, "/", "-"), Fields: map[string]any{"userId": id, "permission": permission, "active": true}})
	}
	return rows
}

func AssistantIn(role auth.Role, account string) context.Context {
	return auth.ContextWithAssistantSession(CallIn(role, account, map[string]any{"class": "assistant"}),
		auth.AssistantCaller{UserID: Person, SessionID: "s1", Label: "helper", Account: account})
}

// Write is w as the Engine hands it to a guard: with the row that is to be stored, by somebody
// who holds what holds says. The Engine alone can set either, so this fills its own fields.
func Write(w *memql.GuardedWrite, row map[string]any, holds func(account, verb, resource string) bool) *memql.GuardedWrite {
	set := func(name string, value any) {
		field := reflect.ValueOf(w).Elem().FieldByName(name)
		reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
	}
	set("row", row)
	set("organizationCapable", holds)
	return w
}
