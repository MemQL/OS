//go:build live

package live

// kinds_live_test.go -- who reads the records of each kind of the apps, where places decide. The
// table says it by hand. A kind is shown by a permission, or its records are somebody's own. Each
// is read with statements of a client's own: whole, one by its id, and counted. A record of
// another account is shown to nobody.

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
)

// itsPersons says of a kind that each record is for the person that it names, and for nobody else.
const itsPersons = "its person"

// secretKind has the tokens of the stores. No record that leads to one brings it along.
const secretKind = "v1:platform:globalSecret"

// shownBy are the kinds of the apps with what shows them. Any one of the permissions is enough.
var shownBy = map[string][]string{
	"v1:branding:brandKit":        {"branding/see"},
	"v1:branding:brandKitVersion": {"branding/see"},
	"v1:branding:brandDefault":    {"branding/see"},

	"v1:campaigns:audience":             {"campaigns/see"},
	"v1:campaigns:template":             {"campaigns/see"},
	"v1:campaigns:senderIdentity":       {"campaigns/see"},
	"v1:campaigns:newsletterBinding":    {"campaigns/see"},
	"v1:campaigns:emailLinks":           {"campaigns/see"},
	"v1:campaigns:journey":              {"campaigns/see"},
	"v1:campaigns:newsletterEngagement": {"campaigns/see"},
	"v1:campaigns:recipient":            {"campaigns/people"},
	"v1:campaigns:consentEvent":         {"campaigns/people"},
	"v1:campaigns:delivery":             {"campaigns/people"},
	"v1:campaigns:newsletterSignup":     {"campaigns/people"},
	"v1:campaigns:journeyEnrollment":    {"campaigns/people"},
	"v1:campaigns:suppression":          {"campaigns/people"},
	"v1:campaigns:singleSendReceipt":    {"campaigns/people"},

	"v1:deployables:package":           {"deployables/see", "pipelines/see"},
	"v1:deployables:packageDeployment": {"deployables/see", "pipelines/see"},
	"v1:deployables:site":              {"deployables/see"},
	"v1:deployables:store":             {"deployables/see"},
	"v1:deployables:customDomain":      {"deployables/see"},
	"v1:deployables:sitePreviewGrant":  {itsPersons},

	"v1:email:sendOperation": {"email/connection"},

	"v1:interface:interfaceVersion":    {"interface/use"},
	"v1:interface:interfaceChoice":     {"interface/use"},
	"v1:interface:interfaceAppearance": {"interface/use"},
	"v1:interface:interfaceVote":       {itsPersons},
	"v1:interface:interfacePreference": {itsPersons},
	"v1:interface:interfaceOwnChoice":  {itsPersons},

	"v1:pipelines:sourceCredential": {itsPersons},

	"v1:wholesale:applicantEmail":        {"wholesale/see"},
	"v1:wholesale:applicantLink":         {"wholesale/see"},
	"v1:wholesale:application":           {"wholesale/see"},
	"v1:wholesale:applicationDecision":   {"wholesale/see"},
	"v1:wholesale:applicationNotice":     {"wholesale/see"},
	"v1:wholesale:wholesaleEmails":       {"wholesale/see"},
	"v1:wholesale:wholesaleProgramEvent": {"wholesale/see"},
	"v1:wholesale:wholesaleSettings":     {"wholesale/see"},
	"v1:wholesale:wholesaleTeam":         {"wholesale/see"},

	"v1:work:workGoal": {itsPersons},
	"v1:work:workRun":  {itsPersons},
	"v1:work:workStep": {itsPersons},
}

func TestEachKindIsReadByItsPermissionLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	w := newTicking(t, ctx)
	theTeams := everyTick(t, enough)

	manager, other := w.becomesManager(t), w.comesIn(t)
	w.managers = []*livePerson{manager}
	members := map[string]*livePerson{}
	for _, kind := range inOrder(shownBy) {
		for _, permission := range shownBy[kind] {
			if members[permission] == nil && slices.Contains(theTeams, permission) {
				members[permission] = w.withTicks(t, permission)
			}
		}
	}
	askers := append([]*livePerson{w.owner, manager, other}, slices.Collect(maps.Values(members))...)
	w.furnishesTicks(t, askers, 3)

	// Everybody has a record of their own of each kind that is somebody's own, and of every kind
	// that names an account there is one of another.
	var own []*held
	kinds := map[string]bool{}
	for _, c := range w.kinds {
		domain := strings.Split(c.Name, ":")[1]
		if dsl.IsCoreDomain(domain) {
			continue
		}
		kinds[c.Name] = true
		if len(shownBy[c.Name]) == 0 {
			t.Errorf("%s: say in shownBy what shows it, or that it is somebody's own", c.Name)
		}
		if slices.Contains(shownBy[c.Name], itsPersons) {
			for _, p := range askers {
				if w.records[c.Name][p.id] == nil {
					own = append(own, w.holds(p.id, c.Name, ""))
				}
			}
		}
	}
	for kind := range shownBy {
		if !kinds[kind] {
			t.Errorf("shownBy has %s, and there is no such kind", kind)
		}
	}
	secret, withToken := w.of(secretKind, theOrgs), w.holds(theOrgs, storeKind, "store with a token")
	if secret == nil {
		t.Fatal("there is no secret to be a store's token")
	}
	w.filled(withToken).fields["storefrontTokenRef"] = secret.fields["name"]
	w.stores(t, append(own, withToken))
	elsewhere := map[string]bool{}
	for kind := range kinds {
		id := kind + ":elsewhere"
		done, err := w.db.ExecContext(ctx, `INSERT INTO "`+theRecords+`" (id, "createdAt", "createdBy", concept, type, schema, payload, provenance)
			SELECT $1, "createdAt", "createdBy", concept, type, schema, payload || '{"accountId":"`+accountKind+`:elsewhere"}', provenance FROM "`+theRecords+`"
			WHERE concept = $2 AND payload ? 'accountId' ORDER BY "createdAt" DESC LIMIT 1`, id, kind)
		if err != nil {
			t.Fatal(err)
		}
		if rows, _ := done.RowsAffected(); rows > 0 {
			elsewhere[id] = true
		}
	}
	if len(elsewhere) < 30 {
		t.Errorf("only %v name an account", inOrder(elsewhere))
	}

	// owners are the records as they stand, by kind and id, with whose each is.
	owners := map[string]map[string]string{}
	for kind := range kinds {
		owners[kind] = map[string]string{}
		field := personField(w.kindNamed(kind))
		rows, err := w.db.QueryContext(ctx, `SELECT DISTINCT ON (id) id, COALESCE(payload->>$2, '') FROM "`+theRecords+`" WHERE concept = $1 ORDER BY id, "createdAt" DESC`, kind, field)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id, owner string
			if err := rows.Scan(&id, &owner); err != nil {
				t.Fatal(err)
			}
			if !elsewhere[id] {
				owners[kind][id] = memql.BareShortId(owner)
			}
		}
		if err := cmp.Or(rows.Err(), rows.Close()); err != nil {
			t.Fatal(err)
		}
		if len(owners[kind]) == 0 {
			t.Errorf("there is no %s to read", kind)
		}
	}
	// sees is what of a kind somebody with these permissions has to be shown.
	sees := func(kind string, p *livePerson, has func(permission string) bool) map[string]bool {
		out := map[string]bool{}
		for id, owner := range owners[kind] {
			if shownBy[kind][0] == itsPersons && owner == p.id || shownBy[kind][0] != itsPersons && slices.ContainsFunc(shownBy[kind], has) {
				out[id] = true
			}
		}
		return out
	}
	reads := func(who string, p *livePerson, kind string, has func(permission string) bool) {
		t.Helper()
		of, may := "concept=="+parser.QuoteString(kind), sees(kind, p, has)
		all := w.asks(p, "read", fmt.Sprintf(`sort(paginate(%s, 500), "createdAt", "asc")`, of))
		shown := w.rowsOf(t, all)
		// What a record leads to comes with it, and is judged by its own kind.
		for id, is := range shown {
			if is == secretKind || kinds[is] && !sees(is, p, has)[id] {
				t.Errorf("%s: reading %s shows %s", who, kind, id)
			}
		}
		for id := range may {
			if shown[id] == "" {
				t.Errorf("%s: reading %s does not show %s: %s", who, kind, id, all.refused)
				break
			}
		}
		one := ""
		for _, id := range inOrder(owners[kind]) {
			if one == "" || !may[id] && may[one] { // one that they may not see, where there is one
				one = id
			}
		}
		for _, id := range []string{one, kind + ":elsewhere"} {
			got := w.rowsOf(t, w.asks(p, "read", of+" && row.id=="+parser.QuoteString(id)))
			if (got[id] != "") != may[id] {
				t.Errorf("%s: reading %s by its id shows it: %v, and it has to be %v", who, id, got[id] != "", may[id])
			}
		}
		if count := w.asks(p, "read", "count("+of+")"); count.refused != "" && len(may) > 0 || count.refused == "" && !strings.Contains(count.body, fmt.Sprintf(`"count":%d`, len(may))) {
			t.Errorf("%s: %s is counted as %s%s, and it has to be %d", who, kind, count.body, count.refused, len(may))
		}
	}
	// Everybody on the team has what is for everybody, and the Owner and the Manager all but money,
	// which shows no kind.
	everybodys := func(permission string) bool {
		return permission != itsPersons && !slices.Contains(theTeams, permission) && permission != "email/connection"
	}
	for _, kind := range inOrder(kinds) {
		if len(shownBy[kind]) == 0 {
			continue
		}
		for who, p := range map[string]*livePerson{"the Owner": w.owner, "the Manager": manager} {
			reads(who, p, kind, func(string) bool { return true })
		}
		w.ticks(t, other, slices.DeleteFunc(slices.Clone(theTeams), func(p string) bool {
			return slices.ContainsFunc(shownBy[kind], func(shows string) bool {
				return p == shows || shows != itsPersons && slices.Contains(theTeams, shows) && needs(t, p, shows)
			})
		}))
		reads("a member with every other tick", other, kind, func(permission string) bool {
			return everybodys(permission) || !slices.ContainsFunc(shownBy[kind], func(shows string) bool {
				return permission == shows || slices.Contains(theTeams, shows) && slices.Contains(theTeams, permission) && needs(t, permission, shows)
			}) && permission != "email/connection"
		})
		for _, permission := range shownBy[kind] {
			if p := members[permission]; p != nil {
				reads("a member with "+permission+" alone", p, kind, func(has string) bool {
					return everybodys(has) || has == permission || slices.Contains(theTeams, has) && needs(t, permission, has)
				})
			}
		}
	}
}

// rowsOf are the records that an answer shows, by their id, with the kind of each.
func (w *answering) rowsOf(t *testing.T, got answered) map[string]string {
	t.Helper()
	out := map[string]string{}
	if got.body == "" {
		return out
	}
	var body any
	mustJSON(t, []byte(got.body), &body)
	var look func(any)
	look = func(value any) {
		switch value := value.(type) {
		case []any:
			for _, one := range value {
				look(one)
			}
		case map[string]any:
			kind, _ := value["concept"].(string)
			if id, _ := value["id"].(string); id != "" && kind != "" {
				out[kind+":"+memql.BareShortId(id)] = kind
			}
			for _, one := range value {
				look(one)
			}
		}
	}
	look(body)
	return out
}
