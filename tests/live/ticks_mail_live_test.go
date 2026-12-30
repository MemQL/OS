//go:build live

package live

// ticks_mail_live_test.go -- the secrets of mail where places decide: a Manager makes
// them, but for the receiver of delivery reports, which is the Owner's. The instance keeps one
// row of each, and no member is let near them.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
)

func TestAManagerSetsMailUpLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	w := newTicking(t, ctx)
	inside, err := memql.ContextAsInstance(memql.ContextWithFreshRead(ctx), "system:ticks-mail-live-test")
	if err != nil {
		t.Fatal(err)
	}
	invited := w.invites(t)
	manager := w.signsIn(t, invited)
	// No call names a Manager yet, so the server writes it into their record here.
	writing := auth.ContextWithToken(auth.ContextWithInternalOrigin(auth.ContextWithAccess(ctx, auth.SystemActor("ticks-live-test"))), &auth.TokenInfo{Subject: "ticks-live-test"})
	if _, err := w.nodes[0].Engine().Execute(writing, fmt.Sprintf(`mutation updateUser(userId: %s, payload: {place: "manager"})`, parser.QuoteString(userKind+":"+manager.id))); err != nil {
		t.Fatal(err)
	}
	manager = w.signsIn(t, invited) // a change of what somebody is ends their session
	member := w.withTicks(t, "campaigns/write", "campaigns/send", "campaigns/set-up")

	receiver := fm{"accountId": "self", "secret": strings.Repeat("s", 43), "subscription": "example",
		"topic": "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/example/providers/Microsoft.Communication/CommunicationServices/example"}
	calls := []struct {
		name string
		args fm
	}{
		{"campaignLinkKey", fm{"rotate": true}},
		{"campaignLinkKey", fm{"rotate": true}},
		{"emailSetFeedbackReceiver", receiver},
		{"emailSetFeedbackReceiver", receiver},
		{"emailClearFeedbackReceiver", nil},
	}
	for _, c := range calls {
		if _, err := member.queries.ExecuteNamed(ctx, c.name, call(t, "builtin "+c.name, c.args)); err == nil || !strings.Contains(err.Error(), "capability_not_held") {
			t.Errorf("%s by a member: %v", c.name, err)
		}
	}
	for _, c := range calls {
		by := manager
		if c.name != "campaignLinkKey" {
			by = w.owner
			if _, err := manager.queries.ExecuteNamed(ctx, c.name, call(t, "builtin "+c.name, c.args)); err == nil || !strings.Contains(err.Error(), "capability_not_held") {
				t.Errorf("%s by a Manager: %v", c.name, err)
			}
		}
		if got := w.does(t, by, "builtin "+c.name, c.args)[0]; got["reason"] != "ok" {
			t.Fatalf("%s answered %v", c.name, got)
		}
	}
	// One row of each, which whoever may made or changed last.
	owner := w.owner.id
	for _, name := range []string{"EMAIL_LINK_KEY", "EMAIL_LINK_KEY_PREVIOUS", "EMAIL_ACS_FEEDBACK"} {
		maker, record := manager.id, invited
		if name == "EMAIL_ACS_FEEDBACK" {
			maker, record = owner, "owner@example.test"
		}
		var added []string
		res, err := w.nodes[0].Engine().Execute(inside, "concept==v1:platform:globalSecret&&payload.name=="+parser.QuoteString(name))
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range memql.MaterializeRows(res) {
			payload, ok := row["payload"].(map[string]any)
			if !ok {
				payload = row
			}
			if row["deleted"] != true && payload["name"] == name {
				added = append(added, memql.BareShortId(fmt.Sprint(payload["addedBy"])))
			}
		}
		var by string
		if err := w.db.QueryRowContext(ctx, `SELECT "createdBy" FROM "MemoryNodes" WHERE concept = 'v1:platform:globalSecret' AND payload->>'name' = $1 ORDER BY "createdAt" DESC LIMIT 1`, name).Scan(&by); err != nil || by != record {
			t.Errorf("%s is on record for %q, %v", name, by, err)
		}
		if !slices.Equal(added, []string{maker}) {
			t.Errorf("%s was added by %v, want one row, by %s", name, added, maker)
		}
	}
}
