package deployables

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/id"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
)

const (
	sandboxGrant    = "v1:deployables:sitePreviewGrant"
	ticketLifetime  = 2 * time.Minute
	sandboxLifetime = 15 * time.Minute
)

var sandboxDenied = fmt.Errorf("%w: sandbox authorization required", memql.ErrCapabilityNotHeld)

type sitePreview struct {
	engine *memql.MemQLEngine
	// reader reads a site's row and names says which row holds a host name,
	// both as the instance.
	reader interface {
		Get(ctx context.Context, concept, id string) (app.Row, bool, error)
	}
	names interface {
		Holder(ctx context.Context, hostname string) (string, bool, error)
	}
	identity *identity.Store
	// standing is a person's place and ticks, the engine's when nil. kept has for a moment
	// what it came to.
	standing func(ctx context.Context, person string) (auth.Standing, error)
	mu       sync.Mutex
	kept     map[string]keptAnswer
}

// keptAnswer is whether somebody may build, and until when that is not asked again.
type keptAnswer struct {
	builds bool
	until  time.Time
}

// A page asks for many files at once. One answer about its person does for them, and a
// permission that is taken away closes the sandbox after this.
const keepsStanding, keepsPeople = 2 * time.Second, 1000

func init() {
	memql.RegisterPlugin("sitePreview", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		e, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("sandbox requires the instance engine")
		}
		return &sitePreview{engine: e, identity: &identity.Store{Engine: e, Logger: p.Logger}}, nil
	})
	app.RegisterWiring("site-preview", func(w *app.Wiring) error {
		p, ok := w.Plugin("sitePreview").(*sitePreview)
		if !ok {
			return errors.New("sandbox provider unavailable")
		}
		var err error
		p.names = w.Hostnames()
		p.reader, err = w.Reader(sites.SiteConcept)
		return err
	})
	memql.RegisterWriteGuard(sandboxGrant, guardSandboxGrant)
}

func (*sitePreview) IntegrationName() string { return "sitePreview" }
func (p *sitePreview) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{{Name: "open", Handler: p.open}, {Name: "authorizeBrowser", Handler: p.authorize}}
}

func sandboxSecret() string {
	var data [32]byte
	rand.Read(data[:])
	return hex.EncodeToString(data[:])
}

func validSandboxSecret(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// The anonymous SDK handoff keeps the existing siteId string field, but
// carries an opaque alias. It binds the hostname to this browser challenge
// without disclosing the row ID or granting any authority to the caller.
func sandboxAlias(host, challenge string) string {
	h := sha256.Sum256([]byte("sandbox-alias-v1\x00" + host + "\x00" + challenge))
	return hex.EncodeToString(h[:])
}

type sandboxTarget struct{ site, host, account, candidate, store string }

func sandboxTargetFor(row app.Row) (sandboxTarget, bool) {
	m := row.Fields
	account, err := memql.BareAccountID(siteText(m, "accountId"))
	binding, _ := m["previewBinding"].(map[string]any)
	target := sandboxTarget{site: row.ID, account: account, host: sites.SandboxHost(siteText(m, "hostname")), candidate: siteText(m, "candidateRef"), store: siteText(binding, "storeId")}
	_, version := sites.BundlePrefix(row.ID, target.candidate)
	return target, err == nil && version && target.host != "" && m["deleted"] != true && (m["status"] == "live" || m["status"] == "draft")
}

func (t sandboxTarget) browserChallenge(nonce string) string {
	return t.digest("browser", nonce, false)
}

// Only this digest crosses the persistence boundary. A ticket and a cookie
// have separate domains even when a caller presents the same bytes for both.
func (t sandboxTarget) digest(challenge, secret string, exchange bool) string {
	data, _ := json.Marshal([]any{"sandbox-v1", exchange, t.site, t.host, t.account, t.candidate, t.store, challenge, secret})
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func sandboxEpoch(n any) (int64, bool) {
	switch v := n.(type) {
	case float64:
		return int64(v), v >= 0 && v < 1<<53 && float64(int64(v)) == v
	case int64:
		return v, v >= 0
	case int:
		return int64(v), v >= 0
	default:
		return 0, false
	}
}

func sandboxPerson(ctx context.Context) (verifier.SessionCredential, bool) {
	user, err := auth.RequirePersonSession(ctx)
	if err != nil || !auth.RoleIsOwnSession(ctx) {
		return verifier.SessionCredential{}, false
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	sid := siteText(claims, "sid")
	epoch, ok := sandboxEpoch(claims["revocation_epoch"])
	// The issuer omits a zero counter from the signed claims.
	return verifier.SessionCredential{UserId: user, SessionId: sid, RevocationEpoch: epoch}, sid != "" && (ok || claims["revocation_epoch"] == nil)
}

func sandboxMember(accounts []memql.PersonAccount, account string) bool {
	bare, err := memql.BareAccountID(account)
	if err != nil {
		return false
	}
	for _, a := range accounts {
		if a.AccountID == bare {
			return a.Role == "owner" || a.Role == "instance-owner" || a.Role == "developer" || a.ClusterRole == auth.RoleDeveloper
		}
	}
	return false
}

// A grant carries neither a role nor a permission. Ask identity and the authoritative account rows on
// the issuing node, the exchange, and every request for a file or settings.
func (p *sitePreview) check(ctx context.Context, person verifier.SessionCredential, t sandboxTarget) error {
	standing := verifier.SessionStanding{Source: sandboxStanding{Store: p.identity, owner: person.UserId}}
	if err := standing.Check(ctx, person); err != nil {
		return err
	}
	if !discovery.NeedsDataRight() {
		return p.checkBuilds(ctx, person.UserId, t.account)
	}
	accounts, err := p.engine.PersonAccounts(ctx, person.UserId)
	if err != nil {
		return err
	}
	if !sandboxMember(accounts, t.account) {
		return sandboxDenied
	}
	return nil
}

// checkBuilds is check's question where places decide: whether the person has the permission to
// build and try, asked in their name, since a request for a file carries nobody. A place is one
// in the instance's own organization and in no other account. What could not be read is
// neither yes nor no, and is not kept.
func (p *sitePreview) checkBuilds(ctx context.Context, person, account string) error {
	if account != "self" {
		return sandboxDenied
	}
	person = memql.BareShortId(person)
	asked := time.Now()
	p.mu.Lock()
	is, known := p.kept[person]
	p.mu.Unlock()
	if !known || !asked.Before(is.until) {
		read := p.standing
		if read == nil {
			read = p.engine.StandingOf
		}
		standing, err := read(ctx, person)
		if err != nil {
			return discovery.NotRead(err)
		}
		is = keptAnswer{standing.HoldsPermission("deployables", "build"), asked.Add(keepsStanding)}
		p.mu.Lock()
		if p.kept == nil || len(p.kept) >= keepsPeople {
			p.kept = map[string]keptAnswer{}
		}
		p.kept[person] = is
		p.mu.Unlock()
	}
	if !is.builds {
		return sandboxDenied
	}
	return nil
}

// tryAgain says whether a refusal is only that something about the person could not be read
// where places decide.
func tryAgain(err error) bool {
	var unread *verifier.StandingUnavailableError
	return errors.As(err, &unread) && !discovery.NeedsDataRight()
}

func (p *sitePreview) target(ctx context.Context, args map[string]any, challenge string) (sandboxTarget, verifier.SessionCredential, error) {
	person, ok := sandboxPerson(ctx)
	if !ok {
		return sandboxTarget{}, person, sandboxDenied
	}
	siteID := siteText(args, "siteId")
	if challenge != "" {
		host := siteText(args, "hostname")
		public, ok := strings.CutPrefix(host, sites.SandboxPrefix)
		if !ok || sites.SandboxHost(public) != host || siteID != sandboxAlias(host, challenge) {
			return sandboxTarget{}, person, sandboxDenied
		}
		holder, found, err := p.names.Holder(ctx, public)
		if err != nil {
			return sandboxTarget{}, person, err
		}
		if !found || !strings.HasPrefix(holder, sites.SiteConcept+":") {
			return sandboxTarget{}, person, sandboxDenied
		}
		siteID = holder
	}
	siteID = strings.TrimPrefix(siteID, sites.SiteConcept+":")
	if siteID == "" || strings.Contains(siteID, ":") {
		return sandboxTarget{}, person, sandboxDenied
	}
	row, found, err := p.reader.Get(ctx, sites.SiteConcept, sites.SiteConcept+":"+siteID)
	if err != nil {
		return sandboxTarget{}, person, err
	}
	t, ok := sandboxTargetFor(row)
	if !found || row.ID != sites.SiteConcept+":"+siteID || !ok {
		return sandboxTarget{}, person, sandboxDenied
	}
	return t, person, p.check(ctx, person, t)
}

func previewResult(data map[string]any) ([]memorynodes.MemoryNode, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return []memorynodes.MemoryNode{{ID: "sitePreview:" + id.NewShortId(), Concept: "integration:sitePreview:result", Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: b}}, nil
}

func (p *sitePreview) open(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	t, _, err := p.target(ctx, args, "")
	if err != nil {
		return nil, err
	}
	return previewResult(map[string]any{"url": "https://" + t.host + "/", "siteId": t.site, "hostname": t.host})
}

func (p *sitePreview) authorize(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	challenge := siteText(args, "challenge")
	if !validSandboxSecret(challenge) {
		return nil, sandboxDenied
	}
	if err := discovery.NotThere("deployables"); err != nil {
		if _, ok := sandboxPerson(ctx); !ok {
			return nil, sandboxDenied
		}
		return nil, cmp.Or(memql.AskForAPlace(ctx), err)
	}
	t, person, err := p.target(ctx, args, challenge)
	if err != nil {
		return nil, err
	}
	if t.host != siteText(args, "hostname") {
		return nil, sandboxDenied
	}
	now := time.Now().UTC()
	ticket := sandboxSecret()
	fields := map[string]any{
		"grantId": sandboxGrant + ":" + id.NewShortId(), "siteId": t.site, "tokenHash": t.digest(challenge, ticket, true),
		"identitySessionId": person.SessionId, "identityEpoch": person.RevocationEpoch,
		"candidateRef": t.candidate, "previewStoreId": t.store,
		"issuedAt": now.Format(time.RFC3339Nano), "expiresAt": now.Add(sandboxLifetime).Format(time.RFC3339Nano),
	}
	if err := p.write(ctx, "createSitePreviewGrant", fields); err != nil {
		return nil, err
	}
	return previewResult(map[string]any{"ticket": ticket, "expiresAt": now.Add(ticketLifetime), "hostname": t.host})
}

// The actor on creation is the signed-in person. Even a direct insert by
// somebody with access to their own grant must not mint, extend or change it.
type sandboxWriteKey struct{}

func (p *sitePreview) write(ctx context.Context, mutation string, fields map[string]any) error {
	call, err := parser.RenderCall("mutation "+mutation, fields)
	if err != nil {
		return err
	}
	ctx = context.WithValue(auth.ContextWithInternalOrigin(ctx), sandboxWriteKey{}, mutation)
	_, err = p.engine.Execute(ctx, call)
	return err
}

func guardSandboxGrant(ctx context.Context, w *memql.GuardedWrite) error {
	if w.Mutation == "revokeSitePreviewGrant" && w.Prior != nil && w.Row()["revokedAt"] != nil {
		return nil
	}
	if !auth.OriginFromContext(ctx).IsInternal() || ctx.Value(sandboxWriteKey{}) != w.Mutation {
		return sandboxDenied
	}
	switch w.Mutation {
	case "createSitePreviewGrant":
		if w.Prior == nil {
			return nil
		}
	case "consumeSitePreviewGrant":
		if memql.HasRowVersionFence(ctx, sandboxGrant, w.ID) && grantCurrent(w.Prior, true, time.Now()) {
			return nil
		}
	}
	return sandboxDenied
}

func grantCurrent(grant map[string]any, exchange bool, now time.Time) bool {
	issued, expires := rowTime(grant, "issuedAt"), rowTime(grant, "expiresAt")
	if grant["revokedAt"] != nil || issued.IsZero() || now.Before(issued) || !now.Before(expires) || !now.Before(issued.Add(sandboxLifetime)) {
		return false
	}
	if exchange {
		return grant["lastSeenAt"] == nil && now.Before(issued.Add(ticketLifetime))
	}
	return !rowTime(grant, "lastSeenAt").IsZero()
}

func (t sandboxTarget) credential(grant map[string]any, exchange bool, now time.Time) (verifier.SessionCredential, bool) {
	account, err := memql.BareAccountID(siteText(grant, "accountId"))
	epoch, ok := sandboxEpoch(grant["identityEpoch"])
	person := verifier.SessionCredential{UserId: siteText(grant, "ownerUserId"), SessionId: siteText(grant, "identitySessionId"), RevocationEpoch: epoch}
	if !ok || person.UserId == "" || person.SessionId == "" ||
		err != nil || account != t.account || !sameSiteID(t.site, siteText(grant, "siteId")) ||
		t.candidate != siteText(grant, "candidateRef") || t.store != siteText(grant, "previewStoreId") ||
		!grantCurrent(grant, exchange, now) {
		return verifier.SessionCredential{}, false
	}
	return person, true
}

// Read the row version alongside the digest. A competing exchange or a
// revocation makes the conditional rotation fail in the write transaction,
// even if two sites nodes received the same one-use ticket.
func (p *sitePreview) admit(ctx context.Context, t sandboxTarget, challenge, secret, replacement string) (time.Time, error) {
	exchange := replacement != ""
	digest := t.digest(challenge, secret, exchange)
	instance, err := memql.ContextAsInstance(ctx, "system:deployables:sandbox")
	if err != nil {
		return time.Time{}, err
	}
	result, err := p.engine.Execute(memql.ContextWithFreshRead(instance), "concept=="+sandboxGrant+" && tokenHash=="+parser.QuoteString(digest))
	if err != nil {
		return time.Time{}, err
	}
	if result == nil || result.Bundle == nil {
		return time.Time{}, sandboxDenied
	}
	node := findSandboxGrant(result.Bundle.Nodes)
	if node == nil {
		return time.Time{}, sandboxDenied
	}
	grant := node.GetPayload().AsMap()
	person, ok := t.credential(grant, exchange, time.Now().UTC())
	if !ok || siteText(grant, "tokenHash") != digest {
		return time.Time{}, sandboxDenied
	}
	if err := p.check(ctx, person, t); err != nil {
		return time.Time{}, err
	}
	if exchange {
		if node.GetCreatedAt() == nil || !grantCurrent(grant, true, time.Now()) {
			return time.Time{}, sandboxDenied
		}
		fenced := memql.ContextWithRowVersionFence(instance, sandboxGrant, node.GetId(), node.GetCreatedAt().AsTime())
		err = p.write(fenced, "consumeSitePreviewGrant", map[string]any{"grantId": node.GetId(), "tokenHash": t.digest(challenge, replacement, false), "lastSeenAt": time.Now().UTC().Format(time.RFC3339Nano)})
		if err != nil {
			return time.Time{}, err
		}
	}
	// A write delayed across the deadline must not release a cookie.
	if !grantCurrent(grant, exchange, time.Now()) {
		return time.Time{}, sandboxDenied
	}
	return rowTime(grant, "expiresAt"), nil
}

// The engine may include referenced users alongside a matching grant.
func findSandboxGrant(nodes []*memqlv1.MemoryNode) *memqlv1.MemoryNode {
	var grant *memqlv1.MemoryNode
	for _, n := range nodes {
		if n.GetConcept() != sandboxGrant {
			continue
		}
		if grant != nil {
			return nil
		}
		grant = n
	}
	return grant
}

// The browser cookie is not a signed identity token. In addition to the
// shared standing rules, bind it to a current session owned by this person.
type sandboxStanding struct {
	*identity.Store
	owner string
}

func (s sandboxStanding) SessionRevocation(ctx context.Context, id string) (bool, bool, string, error) {
	row, err := s.LookupAuthSessionById(ctx, id)
	if err != nil || !sandboxSessionMatches(row, s.owner, time.Now()) {
		return false, false, "", err
	}
	return true, !row.RevokedAt.IsZero(), row.RevokedReason, nil
}

func sandboxSessionMatches(row *identity.AuthSessionRow, owner string, now time.Time) bool {
	return row != nil && now.Before(row.ExpiresAt) && owner != "" && strings.TrimPrefix(row.UserId, "v1:identity:user:") == strings.TrimPrefix(owner, "v1:identity:user:")
}
