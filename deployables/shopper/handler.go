package shopper

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/clientaddr"
	"github.com/MemQL/Engine/core/id"
)

// The two prefixes of the surface on a site's own host. They sit under the
// /_memql/ marker the sites node already reserves, so a site keeps one reserved
// namespace and a bundle can claim neither.
const (
	formPrefix = "/_memql/forms/"
	readPrefix = "/_memql/reads/"
)

// The codes a form's redirect to its RedirectError carries on ?reason=, beside
// the codes the form declares. Stable strings: a site renders its own copy per
// code, so renaming one silently changes what a visitor reads. A code rather
// than a sentence, because the sentence is the site's to write in its own voice
// and language.
const (
	reasonParam    = "reason"
	reasonInvalid  = "invalid"   // the body was not a form, or a declared field failed its rule
	reasonTooLarge = "too_large" // the body grew past the cap while it was read
	reasonFailed   = "failed"    // the construct refused, with no code the form declared, or the site's extra fields could not be used
	reasonClosed   = "closed"    // the instance does not have the form's app
)

// maxUserAgentBytes bounds the User-Agent an Evidence form is handed.
const maxUserAgentBytes = 512

// Executor runs one MemQL statement. The handler holds this rather than the
// engine so the tests can stand in for it.
type Executor interface {
	Execute(ctx context.Context, query string) (*memql.ExecuteResult, error)
}

// Site is the site a request arrived on, as the sites node found it: the row
// looked up by the request's host, its status checked and, on a sandbox host,
// the visitor's pass admitted, exactly as before it serves a file. Nothing in
// it comes from the request.
type Site struct {
	ID          string // the site row's id
	OwnerUserID string // whose record what the site's forms make stays on
	AccountID   string
	StoreID     string // as the binding in force holds it
	Enabled     bool   // the site's shopperForms
	Sandbox     bool
	Host        string // the canonical host the site was found for: its hostname, a live custom domain, or its sandbox host
}

// Handler serves the forms and reads apps declare, and the pages apps
// register, for one site at a time, and runs each declared construct as nobody
// (visitorContext).
type Handler struct {
	// Engine runs the declared constructs. Required.
	Engine Executor
	// Limits holds the budgets a visitor spends from. Required: there is no
	// unlimited surface.
	Limits *Limits
	Logger *slog.Logger     // nil means slog.Default()
	Now    func() time.Time // nil means time.Now
	// Pages serves the registered page sets, by App, as BindPages binds them.
	// Nil: every page path is the plain 404.
	Pages map[string]PageServer
}

func (h Handler) logger() *slog.Logger {
	if h.Logger == nil {
		return slog.Default()
	}
	return h.Logger
}

func (h Handler) now() time.Time {
	if h.Now == nil {
		return time.Now()
	}
	return h.Now()
}

// IsSurfacePath reports whether a cleaned path is a form or read path of the
// wire contract, and which.
func IsSurfacePath(p string) (form bool, ok bool) {
	_, _, form, ok = parseSurfacePath(p)
	return form, ok
}

// parseSurfacePath splits /_memql/forms/<app>/<name> or
// /_memql/reads/<app>/<name>. Exactly two segments, each a name the registry
// accepts: a third would be a route the registry can never name, and a path
// the handler parsed without understanding it.
func parseSurfacePath(p string) (app, name string, form, ok bool) {
	var rest string
	switch {
	case strings.HasPrefix(p, formPrefix):
		rest, form = p[len(formPrefix):], true
	case strings.HasPrefix(p, readPrefix):
		rest = p[len(readPrefix):]
	default:
		return "", "", false, false
	}
	app, name, found := strings.Cut(rest, "/")
	if !found || !namePattern.MatchString(app) || !namePattern.MatchString(name) {
		return "", "", false, false
	}
	return app, name, form, true
}

// formOrigins is the cross-origin rule a form post must pass: net/http's
// CrossOriginProtection, with no trusted origin and no bypass. It reads
// Sec-Fetch-Site first, which every browser has sent since 2023, and otherwise
// compares Origin with the request's host. It is not an exact Origin match on
// purpose: a sandbox page carries Referrer-Policy: no-referrer, under which a
// browser posts a native form with Origin: null, while Sec-Fetch-Site still
// says same-origin. A request with neither header passes, as a non-browser's
// does; a non-browser can write any header it likes, and the limit holds it.
var formOrigins = http.NewCrossOriginProtection()

// Serve answers one request for a surface path on site. Each refusal ends the
// request, and every refusal comes before the construct runs. A page path
// goes to its own branch first (servePage), and none of the steps below
// applies to it.
func (h Handler) Serve(w http.ResponseWriter, r *http.Request, site Site) {
	// The path is cleaned as the sites node cleans it to decide the request is
	// the surface's.
	route := path.Clean(r.URL.Path)
	if set, ok := pageApp(route); ok {
		h.servePage(w, r, site, set)
		return
	}

	// 1. Route.
	app, name, isForm, ok := parseSurfacePath(route)
	if !ok {
		notFound(w, r)
		return
	}
	var form Form
	var read Read
	if isForm {
		form, ok = FormFor(app, name)
	} else {
		read, ok = ReadFor(app, name)
	}
	if !ok {
		notFound(w, r)
		return
	}

	// 2. Site. Off is the plain 404, not a refusal: a site that has not turned
	// the surface on must look as if it has no such path, not as if it has one
	// it is guarding. A site with no owner has nobody on whose record what its
	// forms make would stay, and is refused. A site with no store in force is
	// refused too, on every host: a row written with no store is one no
	// storefront read can ever scope to.
	if !site.Enabled || form.Enabled != nil && !form.Enabled() || read.Enabled != nil && !read.Enabled() {
		notFound(w, r)
		return
	}
	site.OwnerUserID, site.StoreID = strings.TrimSpace(site.OwnerUserID), strings.TrimSpace(site.StoreID)
	if site.OwnerUserID == "" || site.StoreID == "" {
		h.logger().Warn("shopper: refusing a request to a site with no owner or no store in force",
			"component", "shopper", "site", site.ID,
			"hasOwner", site.OwnerUserID != "", "hasStore", site.StoreID != "")
		refuse(w, notAvailable)
		return
	}

	// 3. Method. A GET must never write, because link scanners and prefetchers
	// follow links; a read takes nothing but GET.
	if isForm && r.Method != http.MethodPost || !isForm && r.Method != http.MethodGet {
		refuse(w, notAvailable)
		return
	}

	if isForm {
		// 4. Cross-origin.
		if formOrigins.Check(r) != nil {
			refuse(w, crossOrigin)
			return
		}
		// 5. Size. An honest Content-Length over the cap is refused before a
		// byte is read; a body that grows past it is refused while it is read.
		if r.ContentLength > maxBodyBytes() {
			refuse(w, tooLarge)
			return
		}
	}

	// 6. Limit. The address is the one the Engine attributes a request to, the
	// same the evidence records, so the two never disagree about who a visitor
	// is. It is spelled as IPv4 when it is IPv4-mapped, and is the zero address
	// when the request yields none.
	client, _ := clientaddr.FromRequest(r)
	client = client.Unmap()
	allow := h.Limits.AllowRead
	if isForm {
		allow = h.Limits.AllowForm
	}
	if !allow(site.ID, client, h.now()) {
		refuse(w, rateLimited)
		return
	}

	// 6b. App. The site stays live when the instance no longer has the app, and what a visitor
	// would send is refused by name, so that the site's page can say so. Nothing sent is kept.
	if app := form.App + read.App; !read.Stays && auth.AppNow(app) == auth.AppOff {
		if isForm {
			redirect(w, r, form.RedirectError, reasonClosed)
		} else {
			answerRead(w, read, site, http.StatusUnprocessableEntity, errorBody(reasonClosed))
		}
		return
	}

	if isForm {
		h.serveForm(w, r, site, form, client)
		return
	}
	h.serveRead(w, r, site, read)
}

// servePage is Serve's branch for a page of the set the path names. No server
// bound for the set, or a sandbox host, is the plain 404, and a method other
// than GET, HEAD and POST is 405. Otherwise the set's server is handed the
// request as it arrived and the page's two budgets, of which the branch
// spends nothing: the page spends once it has checked its token. The switch,
// the owner, the store, the cross-origin check and the size cap play no part:
// the token is a page's only authority, no cookie rides a page, a provider's
// one-click comes from no page at all, and the page caps its own form.
func (h Handler) servePage(w http.ResponseWriter, r *http.Request, site Site, set string) {
	serve := h.Pages[set]
	if serve == nil || site.Sandbox {
		notFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// The address the forms' and reads' limit counts, step 6.
	client, _ := clientaddr.FromRequest(r)
	serve(w, r, site, pageGuard{h: h, w: w, siteID: site.ID, client: client.Unmap()})
}

// serveForm takes a form post from its values to its answer, steps 7 to 10.
// Every answer is a 303 to a page the form declared, so a refusal renders in
// the site's own design.
func (h Handler) serveForm(w http.ResponseWriter, r *http.Request, site Site, form Form, client netip.Addr) {
	// 7. Values, from the body alone, which is a plain form's encoding and no
	// other. The cap is enforced again while the body is read.
	if !urlEncoded(r.Header.Get("Content-Type")) {
		redirect(w, r, form.RedirectError, reasonInvalid)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes())
	if err := r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		reason := reasonInvalid
		if errors.As(err, &tooBig) {
			reason = reasonTooLarge
		}
		redirect(w, r, form.RedirectError, reason)
		return
	}
	args, ok := declaredArgs(form.Fields, r.PostForm.Get)
	if !ok {
		redirect(w, r, form.RedirectError, reasonInvalid)
		return
	}
	// The fields the site declares beyond the form's own, for a form that has
	// them: asked for only once the form's own have passed, as nobody, held to
	// the rules of a declared field, and each value then judged as a declared
	// field's is. Their values travel as the one argument ExtraArg, so none can
	// stand in for a field of the form's own or for a stamp. A resolver that
	// fails, or a declaration that breaks a rule, is not the visitor's: failed,
	// and logged.
	visitor := visitorContext(r.Context(), site)
	if form.ExtraFields != nil {
		extra, err := form.ExtraFields(visitor, h.Engine, site)
		if err != nil {
			h.logger().Warn("shopper: could not resolve the fields a site declares for a form",
				"component", "shopper", "app", form.App, "form", form.Name, "site", site.ID, "err", err)
			redirect(w, r, form.RedirectError, reasonFailed)
			return
		}
		if err := CheckExtraFields(form, extra); err != nil {
			h.logger().Error("shopper: the fields a site declares for a form break a rule of the surface",
				"component", "shopper", "app", form.App, "form", form.Name, "site", site.ID, "err", err)
			redirect(w, r, form.RedirectError, reasonFailed)
			return
		}
		details, ok := declaredArgs(extra, r.PostForm.Get)
		if !ok {
			redirect(w, r, form.RedirectError, reasonInvalid)
			return
		}
		if len(details) > 0 {
			args[ExtraArg] = details
		}
	}

	// 8. Stamps, written after the declared fields so nothing a request sent can
	// reach these names, whatever a declaration said. The registry already
	// refuses a declared field with one of them; this is the other half. One
	// submission has one id, minted here. The account only for a form that asks
	// for it; the account the construct acts in is on its context either way.
	// Whether the post came through the site's sandbox host, likewise, only for
	// a form that asks.
	ctx, args := privateInput(visitor, site, form.Construct, args, form.ContextOnly)
	args["storeId"] = site.StoreID
	args["siteId"] = site.ID
	args["submissionId"] = id.NewShortId()
	if form.AcceptsAccount {
		args["accountId"] = site.AccountID
	}
	if form.AcceptsSandbox {
		args["sandbox"] = site.Sandbox
	}

	// 9. Run, as nobody, with the site on the context for this construct alone
	// (FormSite). Evidence only for a form that asked for it, on the context
	// and never among the arguments, so nothing posted can stand in for it.
	call, err := statement(form.Kind, form.Construct, args)
	if err != nil {
		h.logger().Error("shopper: could not render a form's construct call",
			"component", "shopper", "app", form.App, "form", form.Name, "construct", form.Construct, "err", err)
		redirect(w, r, form.RedirectError, reasonFailed)
		return
	}
	if form.Evidence {
		ctx = ContextWithEvidence(ctx, Evidence{
			ClientAddress: evidenceAddress(client),
			UserAgent:     cutUTF8(r.UserAgent(), maxUserAgentBytes),
		})
	}
	_, err = h.Engine.Execute(context.WithValue(ctx, formSiteKey{form.Construct}, site), call)

	// 10. Answer. A refusal the form declared is told by name, so the site's
	// page can say what happened; any other error is failed. The log keeps the
	// declared code, or "undeclared", and the error's class, never its text.
	if err != nil {
		code, declared := RefusalCode(err, form.Refusals)
		if !declared {
			code = "undeclared"
		}
		h.logger().Warn("shopper: a form's construct refused the post",
			"component", "shopper", "app", form.App, "form", form.Name, "site", site.ID,
			"refusal", code, "error", constructErrorClass(err))
		reason := reasonFailed
		if declared {
			reason = code
		}
		redirect(w, r, form.RedirectError, reason)
		return
	}
	redirect(w, r, form.RedirectOK, "")
}

// serveRead takes a read from its query to its JSON answer, steps 7 to 10.
func (h Handler) serveRead(w http.ResponseWriter, r *http.Request, site Site, read Read) {
	// 7. Values, from the query.
	args, ok := declaredArgs(read.Fields, r.URL.Query().Get)
	if !ok {
		answerRead(w, read, site, http.StatusBadRequest, errorBody(reasonInvalid))
		return
	}

	// 8. Stamps, after the declared fields, as on a form.
	ctx, args := privateInput(visitorContext(r.Context(), site), site, read.Construct, args, read.ContextOnly)
	args["storeId"] = site.StoreID
	args["siteId"] = site.ID

	// 9. Run, as nobody and in the site's account, as a form's construct does: a
	// declared read may be a builtin, and what a builtin writes is recorded in
	// the site's account like anything else that arrives through the site.
	call, err := statement(read.Kind, read.Construct, args)
	if err != nil {
		h.logger().Error("shopper: could not render a read's construct call",
			"component", "shopper", "app", read.App, "read", read.Name, "construct", read.Construct, "err", err)
		answerRead(w, read, site, http.StatusInternalServerError, errorBody(reasonFailed))
		return
	}
	var told answer
	ctx = context.WithValue(context.WithValue(ctx, readSiteKey{}, site), answerKey{}, &told)
	result, err := h.Engine.Execute(ctx, call)

	// 10. Answer. 422 for a refusal the read declared: the request was
	// understood, and the answer is a reason the caller can act on, not a fault.
	// As on a form, the log keeps only the refusal code and the error's class.
	if err != nil {
		code, declared := RefusalCode(err, read.Refusals)
		if !declared {
			code = "undeclared"
		}
		h.logger().Warn("shopper: a read's construct refused the read",
			"component", "shopper", "app", read.App, "read", read.Name, "site", site.ID,
			"refusal", code, "error", constructErrorClass(err))
		if declared {
			answerRead(w, read, site, http.StatusUnprocessableEntity, errorBody(code))
			return
		}
		answerRead(w, read, site, http.StatusBadGateway, errorBody(reasonFailed))
		return
	}
	// The result keeps its output unexported, and encoding it whole would
	// answer the engine's bookkeeping and lose the rows: answer the selected
	// output of a query, or the nodes that a builtin has for visitors
	// (AnswersVisitors), with node payloads kept.
	rows := memql.MaterializeRows(result)
	if read.Kind == KindBuiltin {
		if !told.given {
			h.logger().Error("shopper: a read's builtin has no answer for visitors",
				"component", "shopper", "app", read.App, "read", read.Name, "construct", read.Construct)
			answerRead(w, read, site, http.StatusInternalServerError, errorBody(reasonFailed))
			return
		}
		nodes := make(map[string]memorynodes.MemoryNode, len(told.nodes))
		for _, node := range told.nodes {
			nodes[node.ID] = node
		}
		rows = memql.MaterializeRows(nodes)
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	body, err := json.Marshal(map[string]any{"data": rows})
	if err != nil {
		h.logger().Error("shopper: could not encode a read's answer",
			"component", "shopper", "app", read.App, "read", read.Name, "site", site.ID, "err", err)
		answerRead(w, read, site, http.StatusInternalServerError, errorBody(reasonFailed))
		return
	}
	answerRead(w, read, site, http.StatusOK, body)
}

// declaredArgs is a construct's arguments from the declared fields, each
// judged by its own rule, and false when one fails it.
//
// An undeclared input is dropped, not refused: a browser posts what the page
// contains, so a hidden token, a honeypot or a stray input the site's author
// added would otherwise turn every submission into an error. A declared field
// that fails its own rule is refused, because that is the declaration's
// contract broken, and the visitor can fix it. A bounded number outside its
// bounds is one.
//
// Every value is text, so one that is not UTF-8, or that carries a NUL, is
// refused the same way, whatever the field. The renderer would put U+FFFD
// where the bytes were, handing the construct a value nobody sent (the
// Engine's QuoteString leaves rejecting invalid UTF-8 to the boundary, and
// this is it), and a NUL is a byte PostgreSQL's jsonb refuses to store.
func declaredArgs(fields []Field, get func(string) string) (map[string]any, bool) {
	args := make(map[string]any, len(fields)+4)
	for _, f := range fields {
		raw := strings.TrimSpace(get(f.Name))
		if raw == "" {
			if f.Required {
				return nil, false
			}
			continue
		}
		if len(raw) > f.EffectiveMaxLength() || !utf8.ValidString(raw) || strings.IndexByte(raw, 0) >= 0 ||
			len(f.Enum) > 0 && !slices.Contains(f.Enum, raw) || !f.MatchesFormat(raw) {
			return nil, false
		}
		if f.Numeric {
			n, err := strconv.Atoi(raw)
			if err != nil || f.Bounded && (n < f.Minimum || n > f.Maximum) {
				return nil, false
			}
			args[f.Name] = n
			continue
		}
		args[f.Name] = raw
	}
	return args, true
}

// statement is the call a declared construct runs as, a form's or a read's:
// its keyword, its name and its arguments, every value encoded by the Engine's
// one renderer, so no value can leave its literal.
func statement(kind, construct string, args map[string]any) (string, error) {
	return parser.RenderCall(CallPrefix(kind)+construct, args)
}

// visitorContext is the context every declared construct runs under: nobody,
// acting in the site's account.
//
// A website works for its visitors whoever made it, and after they have left. So
// no person's rights are borrowed for it. The Engine refuses nobody every write
// and shows them the rows of a public kind alone, so a construct that only runs
// can neither read a record nor change one. What its route is for, it does as
// its own app, one step at a time, for the site that the context names (FormSite,
// ReadSite, PrivateInput), and it holds each step to that site and its account.
//
// The account is the site's, so that what a visitor submits is recorded there. A
// site with no account states none.
//
// And the call is a client's, said explicitly whatever context the request
// arrived with. Internal origin would put every server-only construct within
// reach of a public form, the opposite of a narrowly declared surface. Whoever
// the request may name is dropped likewise: the actor replaces the person, and
// the empty token the name that a row would record as its writer's.
func visitorContext(ctx context.Context, site Site) context.Context {
	ctx = auth.ContextWithToken(auth.ContextWithClientOrigin(ctx), &auth.TokenInfo{})
	return auth.ContextWithCallAccount(auth.ContextWithAnonymousActor(ctx), site.AccountID)
}

// urlEncoded reports whether contentType names the one body a form takes.
func urlEncoded(contentType string) bool {
	media, _, err := mime.ParseMediaType(contentType)
	return err == nil && media == "application/x-www-form-urlencoded"
}

// evidenceAddress is client in its canonical spelling, or "" when the request
// yielded no address: what is not an address is recorded as nothing.
func evidenceAddress(client netip.Addr) string {
	if !client.IsValid() {
		return ""
	}
	return client.String()
}

// cutUTF8 is s cut to at most max bytes, at the start of the character the
// bound falls in, so the cut never leaves half of one.
func cutUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

// notFound is the answer every other /_memql/ path gets from the sites node: a
// plain 404 that no cache keeps, with no refusal header. An undeclared route
// and a site whose switch is off answer with it, so a prober cannot tell the
// surface exists.
func notFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	http.NotFound(w, r)
}

// redirect answers the 303 a plain form post needs: 303 rather than 302,
// because the reply to a POST must be fetched with GET, and a re-POST on
// refresh would write the row twice. The target is the declaration's, which
// the registry holds to a site-relative path, and the reason is a code of the
// surface's own or one the form declared: nothing the request sent reaches
// either. Every form answer is kept by no cache.
func redirect(w http.ResponseWriter, r *http.Request, target, reason string) {
	if reason != "" {
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		target += sep + reasonParam + "=" + reason
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// answerRead writes a read's JSON answer, its cache headers set last, over
// what the sites node set.
//
// A private read, and every read on a sandbox host, is kept by no cache and
// sends no referrer, refusals included: one person's answer must not be served
// to another, and the secret a private read takes must not leave in a Referer.
// A public read's rows are the same for everyone, because there is no visitor
// identity to vary them by, so a storefront that renders one on every page may
// have it cached for a minute; its refusals are not cached.
func answerRead(w http.ResponseWriter, read Read, site Site, status int, body []byte) {
	header := w.Header()
	header.Set("Content-Type", "application/json; charset=utf-8")
	header.Set("X-Content-Type-Options", "nosniff")
	switch {
	case read.Private || site.Sandbox:
		header.Set("Cache-Control", "private, no-store")
		header.Set("Referrer-Policy", "no-referrer")
	case status == http.StatusOK:
		header.Set("Cache-Control", "public, max-age=60")
	default:
		header.Set("Cache-Control", "no-store")
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// errorBody is {"error":"<code>"}.
func errorBody(code string) []byte {
	body, _ := json.Marshal(map[string]string{"error": code})
	return body
}
