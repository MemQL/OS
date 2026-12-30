//go:build live

package live

// answers_records_live_test.go -- the records that everybody is asked about in
// answers_live_test.go: of every kind one for each whose it can be, made from the schema of
// the kind.

import (
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/MemQL/OS/wholesale/program"
)

const (
	accountKind    = "v1:accounts:account"
	userKind       = "v1:identity:user"
	groupKind      = "v1:identity:group"
	membershipKind = "v1:identity:groupMembership"
	roleKind       = "v1:rbac:role"
	rightKind      = "v1:rbac:capability"
	fileKind       = "v1:common:attachment"
	siteKind       = "v1:deployables:site"
	storeKind      = "v1:deployables:store"
	audienceKind   = "v1:campaigns:audience"
	sessionKind    = "v1:identity:authSession"
	credentialKind = "v1:pipelines:sourceCredential"
	grantKind      = "v1:deployables:sitePreviewGrant"

	aTime   = "2031-01-01T00:00:00Z"
	laterOn = "2099-01-01T00:00:00Z"
)

// itsOwn are the kinds of which the instance has the records itself, as it made them when it
// started and when its people came. None of these is made up.
var itsOwn = []string{accountKind, userKind, groupKind, membershipKind, roleKind, rightKind, "v1:identity:clusterSettings", "v1:cluster:cluster",
	"v1:branding:brandKit", "v1:branding:brandKitVersion", "v1:interface:interfaceVersion"}

// held is one record that everybody is asked about, of a kind or of a table that is an app's
// own.
type held struct {
	kind   string
	state  string // where it is one of the others
	id     string // without its kind
	whose  string
	word   string // stands in every text of it
	at     time.Time
	fields fm
}

// personField is the field that names whose a record is.
func personField(c *nodes.Concept) string {
	if c.RowAuthz != nil && c.RowAuthz.Tier == parser.RowAuthzOwned {
		return c.RowAuthz.Owner
	}
	for _, rel := range c.Relationships {
		if rel.Field == "userId" && rel.TargetConcept == userKind {
			return rel.Field
		}
	}
	return ""
}

// placed says whether the records of a kind name the account that they are in. Those of any
// other kind are the organization's, or some person's wherever that person is.
func placed(c *nodes.Concept) bool { return slices.Contains(c.DeclaredFields(), "accountId") }

// sortsOf says whose the records of a kind can be.
func (w *answering) sortsOf(c *nodes.Concept) []string {
	person, required, only := personField(c), schemaOf(c).Required, onlyOf[c.Name]
	return slices.DeleteFunc(slices.Clone(sortsHere()), func(whose string) bool {
		account := w.accountOf(whose)
		switch {
		case only != nil && !slices.Contains(only, whose), account == "" && slices.Contains(required, "accountId"):
			return true
		case nobodysIn(account) == whose: // it names no person
			return slices.Contains(required, person) || !placed(c) && account != "self"
		}
		return person == "" || !placed(c) && account == ""
	})
}

type schema struct {
	Properties map[string]fm
	Required   []string
}

func schemaOf(c *nodes.Concept) (is schema) {
	raw, err := c.DefinitionSchema()
	if err == nil {
		err = json.Unmarshal(raw, &is)
	}
	if err != nil {
		panic(fmt.Sprint(c.Name, ": ", err))
	}
	return is
}

// says are the fields of which a kind's records say more than their schema does, so that the
// apps take them for real. {word} is the record's own word, {digest} that of its address, and
// a kind in braces the record of that kind that goes with it. A field that says nil is left
// out.
var says = map[string]fm{
	"v1:accounts:account":            {"domains": nil, "defaultDomain": nil},
	"v1:campaigns:audience":          {"confirmation": "required"},
	"v1:campaigns:recipient":         {"email": anAddress, "emailDigest": "{digest}", "subscriptionStatus": "subscribed", "unsubscribedAt": nil},
	"v1:campaigns:consentEvent":      {"emailDigest": "{digest}"},
	"v1:campaigns:delivery":          {"email": anAddress, "journeyId": "{v1:campaigns:journey}", "status": "sent", "skipReason": nil, "lastError": nil, "templateRevision": nil},
	"v1:campaigns:emailLinks":        {"hostname": "{v1:deployables:site.hostname}"},
	"v1:campaigns:journey":           {"trigger": fm{"kind": "joined", "audienceId": "{v1:campaigns:audience}"}, "steps": aJourney, "activatedAt": nil, "closedAt": nil, "retiredAt": nil, "lastError": nil},
	"v1:campaigns:journeyEnrollment": {"emailDigest": "{digest}", "status": "failed", "stepId": "rest", "stepIndex": 1, "completedAt": nil, "exitReason": nil, "nextAt": nil},
	"v1:campaigns:newsletterBinding": {"storeId": "{v1:deployables:store}", "testingAudienceId": ""},
	"v1:campaigns:newsletterSignup":  {"email": anAddress, "emailDigest": "{digest}", "siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}"},
	"v1:campaigns:senderIdentity":    {"address": anAddress, "replyTo": ""},
	"v1:campaigns:suppression":       {"emailDigest": "{digest}", "domain": "", "reason": "manual", "liftedAt": nil},
	"v1:campaigns:template":          maps.Clone(aLetter),
	"v1:cluster:node":                {"health": "offline"},
	"v1:deployables:customDomain":    {"accountId": "{account}", "hostname": "www.{word}.example", "status": "live", "failureReason": "", "failureDetail": "", "removedAt": nil},
	"v1:deployables:package": {"repoUrl": aRepository, "repoRef": "main", "declares": nil, "autoDeploy": false, "updateAvailable": nil, "latestKnownVersion": aCommit,
		"connectedBy": nil, "connectionEnded": nil, "connectionEndedAt": nil, "connectionToldAt": nil},
	"v1:deployables:packageDeployment": {"status": "succeeded", "sourceVersion": aCommit, "automatic": false, "candidates": nil, "error": nil, "builtOn": nil, "scopedTo": nil, "snapshotArtifactId": nil,
		"deployables": []any{fm{"siteId": siteKind + ":{v1:deployables:site}", "name": aWebsitesName, "bundleRef": "blob://sites/{v1:deployables:site}/second/", "candidateRef": "blob://sites/{v1:deployables:site}/third/"}},
		"report":      fm{"sourceVersion": aCommit, "deployables": []any{fm{"name": aWebsitesName, "kind": "shopify_storefront", "binding": theStore, "testing": fm{"binding": fm{"store": "{store for trying.domain}"}}}}}},
	"v1:deployables:site": {"hostname": "{word}.example.test", "kind": "shopify_storefront", "status": "live", "deleted": nil, "bundleRef": "blob://sites/{word}/second/",
		"candidateRef": "blob://sites/{word}/third/", "candidateArtifactId": nil, "binding": fm{"storeId": "{v1:deployables:store}"}, "previewBinding": fm{"storeId": "{store for trying}"},
		"settings": fm{"greeting": "{word}"}, "sandboxSettings": fm{"greeting": "{word}"}, "storeSettings": nil},
	"v1:deployables:sitePreviewGrant":    {"candidateRef": "blob://sites/{v1:deployables:site}/third/", "expiresAt": laterOn, "revokedAt": nil},
	"v1:deployables:store":               {"accountId": "{account}", "domain": "{word}.myshopify.com", "storefrontTokenRef": "", "apiVersion": "2026-07", "isDevelopment": false},
	"v1:identity:accessRequest":          {"email": anAddress, "reviewedAt": nil, "reviewedBy": nil, "invitationId": nil},
	"v1:identity:account":                {"archivedAt": nil},
	"v1:identity:approvalRequest":        {"approvedBy": nil, "usedAt": nil, "expiresAt": laterOn},
	"v1:identity:auditEvent":             {"category": "data"}, // of which a page has room for all
	"v1:identity:authCode":               {"consumedAt": nil, "expiresAt": laterOn},
	"v1:identity:authSession":            {"revokedAt": nil, "revokedReason": nil, "expiresAt": laterOn, "subject": "{person}"},
	"v1:identity:connectTicket":          {"consumedAt": nil, "expiresAt": laterOn},
	"v1:identity:deviceCode":             {"approvedAt": nil, "approvedByUserId": nil, "deniedAt": nil, "redeemedAt": nil, "expiresAt": laterOn},
	"v1:identity:enrolmentToken":         {"consumedAt": nil, "revokedAt": nil, "expiresAt": laterOn},
	"v1:identity:identity":               {"identityType": "api_key", "credentials": fm{"keyHash": "{word}"}},
	"v1:identity:invitation":             {"accountId": "v1:identity:account:{account}", "accountRole": "member", "inviteeEmail": anAddress, "inviteeId": nil, "inviteeRole": "viewer", "expiresAt": laterOn, "respondedAt": nil, "groupIds": []any{groupKind + ":{group}"}},
	"v1:identity:oauthClient":            {"redirectURIsJSON": `["https://program.example/signed-in"]`, "corsOriginsJSON": `[]`},
	"v1:identity:magicLinkRequest":       {"email": anAddress, "approvedAt": nil, "consumedAt": nil, "expiresAt": laterOn, "invitationId": nil},
	"v1:pipelines:sourceCredential":      {"host": "github.com", "revokedAt": nil, "encryptedValue": "{sealedToken}"},
	"v1:platform:inboundRequest":         {"status": "failed", "nextAttemptAt": aTime},
	"v1:platform:outboundRequest":        {"status": "sent", "nextAttemptAt": nil},
	"v1:rbac:grant":                      {"subjectId": "{person}", "resourceType": "app:{word}"},
	"v1:wholesale:application":           {"applicantEmail": anAddress, "siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}", "details": fm{"note": "{word}"}, "sealedDetails": fm{"taxId": "{sealed}"}, "sealedFingerprints": nil},
	"v1:wholesale:applicationDecision":   {"applicationId": "{v1:wholesale:application}", "decidedBy": "{person}", "siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}"},
	"v1:wholesale:applicationNotice":     {"applicationId": "{v1:wholesale:application}", "siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}"},
	"v1:wholesale:wholesaleProgramEvent": {"applicationId": "{v1:wholesale:application}", "siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}"},
	"v1:wholesale:wholesaleSettings":     {"siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}", "applicationFields": []any{fm{"name": "taxId", "maxLength": 20, "sealed": true}}},
	"v1:wholesale:wholesaleTeam":         {"email": anAddress, "senderId": "{v1:campaigns:senderIdentity}", "storeId": "{v1:deployables:store}"},
	"v1:work:workRun":                    {"goalId": "{v1:work:workGoal}"},
	"v1:work:workStep":                   {"runId": "{v1:work:workRun}", "app": "campaigns", "task": "audiences"},
}

// others are records in another state than those of their kind above, by the name that a
// placeholder has for them.
var others = map[string]struct {
	kind string
	says fm
}{
	"letter that asks to confirm": {"v1:campaigns:template", fm{"textBody": "Hello.\n\nConfirm: {{confirmUrl}}\n\nUnsubscribe: {{unsubscribeUrl}}",
		"htmlBody": `<p>Hello.</p><p><a href="{{confirmUrl}}">Confirm</a></p><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`}},
	"automation that is on":        {"v1:campaigns:journey", fm{"status": "active", "activatedAt": aTime}},
	"newsletter":                   {"v1:campaigns:journey", fm{"trigger": fm{"kind": "newsletter", "audienceId": "{v1:campaigns:audience}"}}},
	"letter of no series":          {"v1:campaigns:template", nil},
	"sender of no series":          {"v1:campaigns:senderIdentity", nil},
	"request that is given up":     {"v1:platform:inboundRequest", fm{"attempts": 4}},
	"request that is held":         {"v1:platform:inboundRequest", fm{"nextAttemptAt": ""}},
	"setting for new people":       {"v1:platform:globalVariable", fm{"name": "MEMQL_DEFAULT_USER_LANGUAGE"}},
	"store for trying":             {storeKind, fm{"isDevelopment": true}},
	"source without a connection":  {"v1:deployables:package", fm{"connectionEnded": "person", "connectionEndedAt": aTime, "connectionToldAt": aTime}},
	"website that is off":          {siteKind, fm{"status": "disabled", "shopperForms": false}},
	"application that is approved": {"v1:wholesale:application", nil},
	"approval":                     {"v1:wholesale:applicationDecision", fm{"applicationId": "{application that is approved}", "transition": "approve"}},
	"badge":                        {"v1:identity:identity", fm{"identityType": "badge", "credentials": fm{"keyHash": "{word}", "registeredBy": "{person}"}}},
	"token of an account":          {"v1:identity:identity", fm{"identityType": "account_token", "credentials": fm{"accountId": "{v1:identity:account}", "keyHash": "{word}", "mintedBy": "{person}"}}},
	"token of a node":              {"v1:identity:identity", fm{"identityType": "node_token", "credentials": fm{"nodeId": "{v1:cluster:node}", "nodeType": "bff", "keyHash": "{word}", "mintedBy": "{person}"}}},
}

// saysBy are the few records that are in another state than most.
var saysBy = map[string]map[string]fm{
	"v1:deployables:package": {theInstOwners: {"status": "archived"},
		theOrgs: {"credentialId": credentialKind + ":{managersConnection}", "connectedBy": userKind + ":{manager}"}},
	"v1:deployables:packageDeployment": {theOrgOwners: {"status": "awaiting_confirm", "finishedAt": nil, "snapshotArtifactId": "blob://packages/snapshots/v1:deployables:package:{v1:deployables:package}/" + aCommit + ".tar.gz"},
		aMembers: {"deployables": []any{fm{"siteId": siteKind + ":{v1:deployables:site}", "name": aWebsitesName, "bundleRef": "blob://sites/{v1:deployables:site}/first/"}}}},
}

const (
	anAddress     = "{word}@example.test"
	aWebsitesName = "{v1:deployables:site.packageDeployableName}"
	aRepository   = "https://github.com/example/sample" // the one that sourceFixture has
	aSourceToken  = "test-only-source-token"
)

var theStore = fm{"store": "{v1:deployables:store.domain}"}

// aLetter is what a template says, and aJourney what an automation does.
var (
	aLetter = fm{"subject": "{word}", "preheader": "", "purpose": "marketing", "status": "ready", "textBody": "Hello.\n\nUnsubscribe: {{unsubscribeUrl}}",
		"htmlBody": `<p>Hello.</p><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`}
	aJourney = []any{fm{"id": "ask", "kind": "confirm", "templateId": "{letter that asks to confirm}", "senderIdentityId": "{v1:campaigns:senderIdentity}"}, fm{"id": "rest", "kind": "wait", "days": 3},
		fm{"id": "hello", "kind": "send", "templateId": "{v1:campaigns:template}", "senderIdentityId": "{v1:campaigns:senderIdentity}"}}
)

// makeRecords has a record of each kind for each of these whose it can be, but for those that
// the instance has itself, and what the apps keep in tables of their own beside them.
func (w *answering) makeRecords(t *testing.T, sorts []string) {
	t.Helper()
	var made []*held
	sites := w.kindOf(siteKind)
	for _, c := range w.kinds {
		if slices.Contains(itsOwn, c.Name) {
			continue
		}
		of := w.sortsOf(c)
		if slices.Contains(oneEach, c.Name) {
			of = w.sortsOf(sites)
		}
		for _, sort := range of {
			if !slices.Contains(sorts, sort) {
				continue
			}
			one := w.holds(sort, c.Name, "")
			if one.whose = sort; personField(c) == "" {
				one.whose = nobodysIn(w.accountOf(sort))
			}
			made = append(made, one)
		}
	}
	for _, name := range inOrder(others) {
		for _, sort := range w.sortsOf(w.kindOf(others[name].kind)) {
			if slices.Contains(sorts, sort) {
				made = append(made, w.holds(sort, others[name].kind, name))
			}
		}
	}
	for _, one := range made {
		if as := numberedAs[cmp.Or(one.state, one.kind)]; as != "" {
			delete(w.all, one.kind+":"+one.id)
			one.id = fmt.Sprint(w.fills(as, one))
			w.all[one.kind+":"+one.id] = one
		}
	}
	// A website that has no store yet, for each account.
	for _, sort := range sorts {
		if account := w.accountOf(sort); account != "" && nobodysIn(account) == sort {
			one := &held{kind: siteKind, id: "unbound" + account, word: "unbound" + account, whose: sort}
			w.all[siteKind+":"+one.id] = one
			made = append(made, one)
			w.filled(one)
			delete(one.fields, "binding")
			delete(one.fields, "previewBinding")
		}
	}
	// What has been analysed was read again since.
	slices.SortStableFunc(made, func(a, b *held) int {
		return cmp.Compare(map[bool]int{true: 1}[a.kind == "v1:deployables:package"], map[bool]int{true: 1}[b.kind == "v1:deployables:package"])
	})
	w.stores(t, made)
	w.makesTheRest(t, sorts)
}

// stores writes these records down.
func (w *answering) stores(t *testing.T, made []*held) {
	t.Helper()
	var changes []change
	for i, one := range made {
		w.filled(one)
		// All are older than what the job that files records under accounts has seen.
		one.at = w.filed.Add(time.Duration(i-len(made)) * time.Microsecond)
		changes = append(changes, change{what: one.kind, id: one.id})
	}
	for part := range slices.Chunk(made, 200) {
		var values []string
		var args []any
		for _, one := range part {
			payload, _ := json.Marshal(one.fields)
			by := "system:sample"
			if p := w.people[one.whose]; p != nil {
				by = p.id
			}
			n := len(args)
			values = append(values, fmt.Sprintf(`($%d, $%d, $%d, $%d, 'object', '{}', $%d, '{"kind":"system","name":"sample"}')`, n+1, n+2, n+3, n+4, n+5))
			args = append(args, one.kind+":"+one.id, one.at, by, one.kind, string(payload))
		}
		w.runs(t, `INSERT INTO "`+theRecords+`" (id, "createdAt", "createdBy", concept, type, schema, payload, provenance) VALUES `+strings.Join(values, ", "), args...)
	}
	w.readsAgain(t, changes)
}

// runs has the store do something itself.
func (w *answering) runs(t *testing.T, statement string, args ...any) {
	t.Helper()
	if _, err := w.db.ExecContext(w.ctx, statement, args...); err != nil {
		t.Fatal(err, statement)
	}
}

// The tables that are an app's own, as the answers name them.
const (
	aReview    = "review"
	aMachine   = "machine"
	aRequested = "request"
	aModel     = "gemma4:e4b"
	aSchema    = `{"type":"object","additionalProperties":false,"required":["edit"],"properties":{"edit":{"type":"string"}}}`
)

// makesTheRest puts what goes with these records into the tables that are no kind's: a
// website's name, a review that waits and one that is out, a visit, and a machine.
func (w *answering) makesTheRest(t *testing.T, sorts []string) {
	t.Helper()
	for _, sort := range sorts {
		for _, website := range []string{siteKind, "website that is off"} {
			if site := w.records[website][sort]; site != nil && site.whose == sort {
				w.runs(t, `INSERT INTO instance_hostnames (hostname, holder) VALUES ($1, $2)`, site.fields["hostname"], siteKind+":"+site.id)
			}
		}
		if site := w.records[siteKind][sort]; site != nil && site.whose == sort {
			for _, version := range []string{"first", "second", "third", "fourth"} {
				if err := os.MkdirAll(filepath.Join(w.files, "sites", site.id, version), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(w.files, "sites", site.id, version, "index.html"), []byte("Hello"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			account := accountKind + ":" + w.accountOf(sort)
			if w.accountOf(sort) == "" {
				continue
			}
			store := w.of(storeKind, sort).id
			w.runs(t, `INSERT INTO deployables_review_policy (account_id, site_id, store_id, display, approver) VALUES ($1, $2, $3, true, 'somebody')`, account, site.id, store)
			for _, state := range []string{"waiting", "published", "declined", "removed"} {
				one := w.holds(sort, aReview+" "+state, "")
				w.runs(t, `INSERT INTO deployables_reviews (account_id, site_id, store_id, review_id, product, author, title, body, state) VALUES ($1, $2, $3, $4, 'item', $5, $5, $5, $6)`, account, site.id, store, one.id, one.id+".text", state)
				if state == "declined" { // and somebody has yet to look at it again
					w.runs(t, `INSERT INTO deployables_review_decisions (account_id, site_id, store_id, review_id, revision, version, actor, action, reason) VALUES ($1, $2, $3, $4, 1, 0, 'somebody', 'escalate', 'unrelated')`, account, site.id, store, one.id)
				}
			}
			w.runs(t, `INSERT INTO deployables_review_requests (account_id, site_id, store_id, product, line_digest, token_digest, verified, issued_at) VALUES ($1, $2, $3, 'item', $4, $5, true, now() - interval '1 hour')`,
				account, site.id, store, digestOf(site.id), digestOf(purchaseLink(site.id)))
			w.runs(t, `INSERT INTO deployables_audience (account_id, site_id, at, visitor, event, page, source, device, browser, os) VALUES ($1, $2, now() - interval '1 hour', $2, $2, '/', 'Direct', 'Desktop', 'Other', 'Other')`, account, site.id)
		}
		if p := w.people[sort]; p != nil && w.accountOf(sort) != "" {
			w.addsMachine(t, sort, queue.Actor{Account: w.accountOf(sort), Person: p.id})
		}
	}
}

// purchaseLink is what stands in the letter to somebody who has bought an item on that
// website, so that they can say what they think of it.
func purchaseLink(site string) string {
	sum := sha256.Sum256([]byte("bought on " + site))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func digestOf(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

// addsMachine gives this person a machine like the one that was paired, and a request that no
// machine has taken yet.
func (w *answering) addsMachine(t *testing.T, sort string, owner queue.Actor) {
	t.Helper()
	one, asked := w.holds(sort, aMachine, ""), w.holds(sort, aRequested, "")
	var payload []byte
	if err := w.db.QueryRowContext(w.ctx, `SELECT payload FROM fleet_machine WHERE id = $1`, w.machine).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var machine queue.StoredMachine
	mustJSON(t, payload, &machine)
	machine.Agent, machine.Owner, machine.Name, machine.Models = queue.Agent{Account: owner.Account, ID: one.id}, owner, one.id, []queue.Offer{{Name: aModel, Context: 8192, Tested: true}}
	payload, _ = json.Marshal(machine)
	w.runs(t, `INSERT INTO fleet_account (account) VALUES ($1) ON CONFLICT DO NOTHING`, owner.Account)
	w.runs(t, `INSERT INTO fleet_machine (account, id, payload) VALUES ($1, $2, $3)`, owner.Account, one.id, string(payload))
	w.runs(t, `INSERT INTO fleet_device (account, id, digest, hardware) SELECT $1, $2, $2, hardware FROM fleet_device WHERE id = $3`, owner.Account, one.id, w.machine)
	w.runs(t, `INSERT INTO fleet_presence (account, id, seen) VALUES ($1, $2, now() + interval '1 hour')`, owner.Account, one.id)

	// Each account counts its requests by itself, and here no two have the same number.
	ticket := w.words
	w.runs(t, `UPDATE fleet_account SET next_ticket = $2 WHERE account = $1`, owner.Account, ticket)
	asked.id = fmt.Sprint(ticket)
	now := time.Now().UTC().Add(10 * time.Minute) // so that it does not run out before everything is asked
	call := queue.StoredCall{Ticket: asked.id, Actor: owner, Created: now, Deadline: now.Add(10 * time.Minute),
		Request: queue.Request{Purpose: "example", Reference: asked.word, Messages: []queue.Message{{Role: "user", Text: "Hello"}}, Size: queue.Small, Any: true, Within: 10 * time.Minute}, Schema: []byte(aSchema)}
	payload, _ = json.Marshal(call)
	w.runs(t, `INSERT INTO fleet_call (account, ticket, created, collected, payload) VALUES ($1, $2, $3, false, $4)`, owner.Account, ticket, now, string(payload))
}

// oneEach are the kinds of which every website has one of its own, though they name nobody.
var oneEach = []string{storeKind}

// onlyOf are the kinds that not everybody has a record of who could: an account has one with
// its links in emails, whoever wrote it, and the token for a repository is always a person's.
var onlyOf = map[string][]string{"v1:campaigns:emailLinks": {theOrgOwners, aClientPersons, aClosedPersons}, credentialKind: ofSomebody}

// numberedAs are the records that have the id of what they go with.
var numberedAs = map[string]string{"v1:wholesale:wholesaleSettings": "{" + storeKind + "}", "v1:wholesale:wholesaleTeam": "{" + storeKind + "}", "v1:campaigns:emailLinks": "{account}",
	"approval": "{application that is approved}-1"}

// nobodysIn is whose a record is that names nobody, in that account.
func nobodysIn(account string) string {
	return map[string]string{"self": theOrgs, "": nobodys, openClient: aClients, closedClient: aClosedClients}[account]
}

func (w *answering) kindOf(name string) *nodes.Concept {
	return w.kinds[slices.IndexFunc(w.kinds, func(c *nodes.Concept) bool { return c.Name == name })]
}

func (w *answering) kindNamed(name string) *nodes.Concept {
	if at := slices.IndexFunc(w.kinds, func(c *nodes.Concept) bool { return c.Name == name }); at >= 0 {
		return w.kinds[at]
	}
	return nil
}

// holds begins a record that goes with those of this sort. One that is among the others has
// the name there for its state.
func (w *answering) holds(sort, kind, state string) *held {
	w.words++
	word := fmt.Sprintf("held%dx", w.words)
	one := &held{kind: kind, state: state, id: word, word: word, whose: sort}
	name := cmp.Or(state, kind)
	if w.records[name] == nil {
		w.records[name] = map[string]*held{}
	}
	w.records[name][sort], w.byWord[word], w.all[kind+":"+word] = one, one, one
	return one
}

// of is the record of a kind that goes with those of this sort: the one of the same, or
// where the kind has none, one that is nobody's in the same account. The records of some kinds
// are in no account: there one of the same person goes with it, or else the organization's.
func (w *answering) of(kind, sort string) *held {
	near := []string{sort, nobodysIn(w.accountOf(sort))}
	if c := w.kindNamed(cmp.Or(others[kind].kind, kind)); c != nil && !placed(c) {
		if sort == theirsUnplaced {
			near = append(near, theirs)
		}
		near = append(near, theOrgs, theInstOwners)
	}
	for _, sort := range near {
		if one := w.records[kind][sort]; one != nil {
			return one
		}
	}
	return nil
}

var placeholder = regexp.MustCompile(`\{([a-z][A-Za-z0-9: ]*)(?:\.([A-Za-z]+))?\}`)

// fills puts what a placeholder stands for in its place, for what goes with this record.
func (w *answering) fills(value any, one *held) any {
	switch value := value.(type) {
	case string:
		return placeholder.ReplaceAllStringFunc(value, func(found string) string {
			switch parts := placeholder.FindStringSubmatch(found); parts[1] {
			case "account":
				return w.accountOf(one.whose)
			case "person":
				if p := w.people[one.whose]; p != nil {
					return p.id
				}
				return w.owner.id
			case "owner": // of the instance
				return w.owner.id
			case "role": // the one that this person has on the instance
				var role string
				if err := w.db.QueryRowContext(w.ctx, `SELECT payload->>'role' FROM "`+theRecords+`" WHERE concept = $1 AND id IN ($2, $3) ORDER BY "createdAt" DESC LIMIT 1`,
					userKind, w.people[one.whose].id, userKind+":"+w.people[one.whose].id).Scan(&role); err != nil {
					panic(err)
				}
				return role
			case "address": // at which this person gets letters
				id := fmt.Sprint(w.fills("{person}", one))
				if names := w.alsoCalled[id]; names != nil {
					return names[0]
				}
				return id + "@example.test"
			case "manager":
				return w.people[theOrgOwners].id
			case "managersConnection":
				return w.records[credentialKind][theOrgOwners].id
			case "word":
				return one.word
			case "digest":
				return campaigns.EmailDigest(one.word + "@example.test")
			case "unsubscribeUrl", "confirmUrl", "revision": // which others fill
				return found
			case "mailKey":
				return w.mailKey
			case "screen":
				return w.screens[w.accountOf(one.whose)]
			case "group":
				return w.groups[w.accountOf(one.whose)]
			case "pass":
				return w.pass
			case "startingKit": // the one that an account has before it makes any
				return fmt.Sprintf("starter-%x", sha256.Sum256([]byte(accountKind+":"+w.accountOf(one.whose))))
			case "programRevision":
				return w.programRevision(one.whose)
			case "purchaseLink":
				return purchaseLink(w.of(siteKind, one.whose).id)
			case "sealed", "sealedToken":
				text := map[string]string{"sealed": one.word, "sealedToken": aSourceToken}[parts[1]]
				sealed, _, err := secret.Encrypt(text)
				if err != nil {
					panic(err)
				}
				return sealed
			case "alias": // what the page of a sandbox calls its website
				host := sites.SandboxPrefix + fmt.Sprint(w.fills("{"+siteKind+".hostname}", one))
				sum := sha256.Sum256([]byte("sandbox-alias-v1\x00" + host + "\x00" + aChallenge))
				return hex.EncodeToString(sum[:])
			case "member": // somebody of that account
				return map[string]string{openClient: "clientperson", closedClient: "closedperson"}[w.accountOf(one.whose)] + map[bool]string{true: "somemember"}[w.accountOf(one.whose) == "self"]
			case "somebodyInIt": // somebody who stands in the group of that account
				if one.whose == theirs {
					return w.people[theirs].id
				}
				return map[string]string{"self": "somemember", openClient: "clientperson", closedClient: "closedperson"}[w.accountOf(one.whose)]
			case "stranger": // somebody who is not in it
				return map[bool]string{true: "stray", false: "somemember"}[w.accountOf(one.whose) == "self"]
			case "another": // of the same account
				if one.whose == aDevelopers {
					return "somemember"
				}
				return map[string]string{"self": "seconddev", openClient: "clientowner", closedClient: "closedowner"}[w.accountOf(one.whose)]
			case "colleague": // somebody of that account who is not in its group
				return map[string]string{"self": "seconddev", openClient: "clientowner", closedClient: "closedowner"}[w.accountOf(one.whose)]
			default:
				whose := one.whose
				kind, own := strings.CutPrefix(parts[1], "own ") // of whoever is asked, not of whom it is about
				if own {
					whose = theirs
				}
				other := w.of(kind, whose)
				switch {
				case other == nil:
					w.missing[kind+", "+whose] = true
					return "nothing"
				case parts[2] == "at":
					return other.at.Format(time.RFC3339Nano)
				case parts[2] != "":
					return fmt.Sprint(w.filled(other).fields[parts[2]])
				}
				return other.id
			}
		})
	case []any:
		out := make([]any, len(value))
		for i := range value {
			out[i] = w.fills(value[i], one)
		}
		return out
	case map[string]any:
		out := fm{}
		for k, v := range value {
			out[fmt.Sprint(w.fills(k, one))] = w.fills(v, one)
		}
		return out
	}
	return value
}

// filled is the record with its fields, which are made when somebody first asks for them.
func (w *answering) filled(one *held) *held {
	if one.fields == nil {
		one.fields = w.fieldsOf(one)
	}
	return one
}

func (w *answering) fieldsOf(one *held) fm {
	c := w.kindOf(one.kind)
	targets := map[string]string{}
	for _, rel := range c.Relationships {
		targets[rel.Field] = rel.TargetConcept
	}
	is := schemaOf(c)
	person, account := w.people[one.whose], w.accountOf(one.whose)
	out := fm{}
	for field, value := range is.Properties {
		switch target := targets[field]; {
		case field == personField(c) || target == userKind:
			if person != nil {
				out[field] = userKind + ":" + person.id
			} else if slices.Contains(is.Required, field) {
				out[field] = userKind + ":" + w.owner.id
			}
		case field == "accountId" || field == "account":
			if account != "" {
				out[field] = accountKind + ":" + account
			}
		case target != "":
			if other := w.of(target, one.whose); other != nil {
				out[field] = target + ":" + other.id
			}
		default:
			if value := sampleOf(field, value, one.word); value != nil {
				out[field] = value
			}
		}
	}
	for _, says := range []fm{says[one.kind], others[one.state].says, saysBy[one.kind][one.whose]} {
		for field, value := range says {
			if out[field] = w.fills(value, one); value == nil {
				delete(out, field)
			}
		}
	}
	return out
}

// sampleOf is a value that a field's schema admits, in the record's own word.
func sampleOf(field string, schema fm, word string) any {
	if values, ok := schema["enum"].([]any); ok && len(values) > 0 {
		return values[0]
	}
	if several, ok := schema["oneOf"].([]any); ok && len(several) > 0 {
		first, _ := several[0].(map[string]any)
		return sampleOf(field, first, word)
	}
	switch schema["type"] {
	case "string":
		if schema["format"] == "date-time" || strings.HasSuffix(field, "At") {
			return aTime
		}
		return word + "." + field
	case "integer", "number":
		return 1
	case "boolean":
		return true
	case "array":
		items, _ := schema["items"].(map[string]any)
		if value := sampleOf(field, items, word); value != nil {
			return []any{value}
		}
		return []any{}
	case "object":
		out := fm{}
		properties, _ := schema["properties"].(map[string]any)
		for name, property := range properties {
			if is, _ := property.(map[string]any); is != nil {
				if value := sampleOf(name, is, word); value != nil {
					out[name] = value
				}
			}
		}
		return out
	}
	return nil
}

// findsItsOwn learns whose the records are that the instance made itself.
func (w *answering) findsItsOwn(t *testing.T) {
	t.Helper()
	rows, err := w.db.QueryContext(w.ctx, `SELECT DISTINCT ON (concept, id) concept, id, "createdAt", payload FROM "`+theRecords+`" ORDER BY concept, id, "createdAt" DESC`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var payload []byte
		one := &held{}
		if err := rows.Scan(&one.kind, &one.id, &one.at, &payload); err != nil {
			t.Fatal(err)
		}
		one.id, one.at = memql.BareShortId(one.id), one.at.UTC()
		if w.all[one.kind+":"+one.id] != nil || w.kindNamed(one.kind) == nil {
			continue
		}
		mustJSON(t, payload, &one.fields)
		one.whose = w.whoseIs(one)
		// Of the group that every account has, the apps show nothing and change nothing.
		if one.kind == groupKind && one.fields["kind"] == "account" {
			one.whose = "the group of all its people"
		}
		assets, _ := one.fields["assets"].(map[string]any)
		for asset := range assets {
			one.fields["asset"] = asset
		}
		w.all[one.kind+":"+one.id] = one
		if slices.Contains(itsOwn, one.kind) && one.kind != userKind {
			w.byWord[cmp.Or(w.looks[one.id], one.id)] = one
		}
		if slices.Contains(itsOwn, one.kind) && slices.Contains(sortsHere(), one.whose) && w.records[one.kind][one.whose] == nil {
			if w.records[one.kind] == nil {
				w.records[one.kind] = map[string]*held{}
			}
			w.records[one.kind][one.whose] = one
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// whoseIs says whose a record is, by the person and the account that it names.
func (w *answering) whoseIs(one *held) string {
	c := w.kindNamed(one.kind)
	account, person := "", personField(c)
	switch id, _ := one.fields["accountId"].(string); {
	case one.kind == accountKind:
		account = one.id
	case id != "":
		account = memql.BareShortId(id)
	case !placed(c):
		account = "self"
	}
	switch one.kind {
	case accountKind: // whoever owns it, it is a company's own
		person = ""
	case userKind:
		person = one.id
	case membershipKind:
		person = "userId"
		fallthrough
	default:
		id, _ := one.fields[person].(string)
		person = memql.BareShortId(id)
	}
	if person == "" {
		return cmp.Or(nobodysIn(account), "another account's")
	}
	in, known := map[string]string{"self": "", "": " in no account", openClient: " in a client", closedClient: " in a closed client"}[account]
	if !known {
		in = " in another account"
	}
	for _, sort := range slices.Concat(sortsHere(), []string{aClientOwners, aClosedOwners}) {
		if p := w.people[sort]; p != nil && p.id == person {
			if w.accountOf(sort) == account || !placed(c) {
				return sort
			}
			return sort + in
		}
	}
	return "somebody's" + in
}

// programRevision is what a page would hand to the call that changes the wholesale program of
// this website, for whoever is asked.
func (w *answering) programRevision(whose string) string {
	site, settings := w.of(siteKind, whose), w.of("v1:wholesale:wholesaleSettings", whose)
	if site == nil || settings == nil {
		return "none"
	}
	scope := program.Scope{Account: accountKind + ":" + w.accountOf(whose), Site: site.id, Store: settings.id, Owner: fmt.Sprint(settings.fields["ownerUserId"])}
	review, err := program.Read(scope, "", "", "", func(string) ([]map[string]any, error) { return nil, nil })
	if err != nil {
		return "none"
	}
	return review.Revision(userKind+":"+w.people[theirs].id, site.at, settings.at, time.Time{})
}
