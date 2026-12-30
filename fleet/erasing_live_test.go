//go:build live

package fleet

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/uptrace/bun/driver/pgdriver"
)

// Somebody who is erased leaves no computer, no question and no answer in any table, and
// everybody else goes on working.
func TestFleetErasesSomebodyLive(t *testing.T) {
	ctx := t.Context()
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dbtest.EmptyDatabase(t, "Fleet and somebody who is erased"))))
	t.Cleanup(func() { _ = db.Close() })
	erase := func() {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := erases(ctx, tx, "gone-one", []string{"gone@example.test"}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	erase() // before the app has made its tables

	now := time.Now().UTC()
	p := &provider{db: db, now: func() time.Time { return now }, resolve: func(context.Context, queue.Actor) (queue.Access, error) {
		return queue.Access{Role: "owner"}, nil
	}}
	if err := p.install(ctx); err != nil {
		t.Fatal(err)
	}
	gone, stays := queue.Actor{Account: "self", Person: "gone-one"}, queue.Actor{Account: "self", Person: "stays-one"}
	theirs, others := queue.Agent{Account: "self", ID: "theirs"}, queue.Agent{Account: "self", ID: "others"}
	request := queue.Request{Purpose: "test.preview", Reference: "handle", Size: queue.Small, Any: true, Messages: []queue.Message{{Role: "user", Text: "words"}},
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["edit"],"properties":{"edit":{"type":"string"}}}`)}
	if err := p.with(ctx, "self", func(s *session) error {
		settings := queue.DefaultSettings()
		settings.Models[queue.Small] = []string{"local:4b"}
		if !s.q.Configure(stays, settings) {
			t.Error("the settings")
		}
		for agent, owner := range map[queue.Agent]queue.Actor{theirs: gone, others: stays} {
			if !s.q.PairNamed(owner, agent, agent.ID) || !s.q.Offer(agent, agent.ID, []queue.Offer{{Name: "local:4b", Tested: true, Context: 8192}}) ||
				!s.q.Share(owner, agent, queue.Share{People: []string{"gone-one", "stays-one", "third-one"}}) {
				t.Error(agent.ID)
			}
		}
		for _, who := range []queue.Actor{stays, gone} {
			if got := s.q.Ask(who, request); got.Ticket == "" {
				t.Error("a question", got.Refused)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second) // one's own computer comes first for a moment
	if err := p.with(ctx, "self", func(s *session) error {
		// Each is answered by the computer of the other.
		for _, does := range []queue.Agent{theirs, others} {
			if job, ok := s.q.Take(does); !ok || !s.q.AnswerWith(does, job.Ticket, job.Attempt, []byte(`{"edit":"keep"}`), "", queue.Usage{Model: job.Model}) {
				t.Error("an answer of", does.ID)
			}
		}
		if got := s.q.Ask(stays, request); got.Ticket == "" {
			t.Error("a question", got.Refused)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fleet_device(account,id,digest,hardware,revoked_by) VALUES('self','theirs','a','{}',NULL),('self','others','b','{}','gone-one')`,
		`INSERT INTO fleet_ws_counter(ordinal) VALUES(3)`,
		`INSERT INTO fleet_ws_profile VALUES('self','standard',1,'{}')`,
		`INSERT INTO fleet_workstation(id,account,person,request_id,hostname,platform,arch,profile,state,created_at,expires_at,machine_id,release_sha) VALUES
		('first','self','gone-one','a','lnx-x64-001','linux','x64','{}','rebuilding',now(),now(),'theirs','old'),
		('second','self','stays-one','b','lnx-x64-002','linux','x64','{}','rebuilding',now(),now(),'others','old'),
		('pending','self','gone-one','c','lnx-x64-003','linux','x64','{}','pending',now(),now(),NULL,'old')`,
		`INSERT INTO fleet_ws_rebuild VALUES('self','gone-one','a','first',2),('self','stays-one','b','second',2)`,
		`INSERT INTO fleet_ws_download VALUES('a','first',2,now(),'a'),('b','second',2,now(),'b'),('c','pending',1,now(),'c')`,
		`INSERT INTO fleet_invite(lookup,digest,account,person,expires) VALUES('a','a','self','gone-one',now()),('b','b','self','stays-one',now())`,
		`INSERT INTO fleet_expected(person,account,began,expires,name) VALUES('gone-one','self',now(),now(),'desk'),('stays-one','self',now(),now(),'')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	told := map[string][]string{}
	if err := goesOn(ctx, db, []string{"gone-one", "stays-one", "third-one"}, func(person string, thing memql.GoesOn) {
		told[person] = append(told[person], thing.Name)
	}); err != nil || !reflect.DeepEqual(told, map[string][]string{"gone-one": {"1 computer"}, "stays-one": {"1 computer", "1 question"}}) {
		t.Errorf("of what goes on one reads %v, %v", told, err)
	}
	for range 2 {
		erase()
	}
	var ordinal int
	if err := db.QueryRowContext(ctx, "SELECT ordinal FROM fleet_ws_counter").Scan(&ordinal); err != nil || ordinal != 3 {
		t.Fatal("erasing somebody must not reallocate their computer names", ordinal, err)
	}
	for table, want := range map[string]int{"fleet_workstation": 1, "fleet_ws_rebuild": 1, "fleet_ws_download": 1, "fleet_ws_profile": 1, "fleet_machine": 1, "fleet_presence": 1, "fleet_device": 1, "fleet_invite": 1, "fleet_expected": 1, "fleet_call": 1} {
		rows, err := db.QueryContext(ctx, "SELECT x::text FROM "+table+" x")
		if err != nil {
			t.Fatal(err)
		}
		var left []string
		for rows.Next() {
			var row string
			if err := rows.Scan(&row); err != nil {
				t.Fatal(err)
			}
			left = append(left, row)
		}
		rows.Close()
		named := slices.ContainsFunc(left, func(row string) bool { return strings.Contains(row, "gone-one") })
		if len(left) != want || named != (table == "fleet_device") { // who took a computer away stays
			t.Errorf("%s has %q", table, left)
		}
	}
	if err := p.with(ctx, "self", func(s *session) error {
		machines := s.q.Machines(stays)
		if len(machines) != 1 || !slices.Equal(machines[0].Share.People, []string{"stays-one", "third-one"}) {
			t.Errorf("the computers are %+v", machines)
		}
		if job, ok := s.q.Take(others); !ok || job.Ticket != "3" {
			t.Errorf("the next question is %+v", job)
		}
		return nil
	}); err != nil {
		t.Error("the queue does not start:", err)
	}
}
