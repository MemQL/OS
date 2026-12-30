// Package shopper is the whole of what a site's visitors can reach.
//
// A visitor is nobody to MemQL: no user row, no session, no bearer and no
// actor. An app declares the forms a visitor may post and the reads a visitor
// may make, each on a route of its own, and everything else on that app is as
// unreachable as it was. A declared route runs its construct as nobody, for the
// site the request arrived on, and the declaration bounds what a request may
// name. The construct does what the route is for as its own app, and nothing
// else: no person's rights are in play, so a website goes on working whoever
// made it.
//
// Reach is declared per route rather than per concept. A concept cannot be
// made public without making every row of it readable and writable by
// everyone, and a form that takes a tax identifier must not do that.
//
// The registry is filled at init and fails loudly. Every refusal here is a
// panic, because every caller is an app's init running before the node serves
// anything: a declared server-stamped field name, a duplicate route, an
// absolute redirect or a name that is not one path segment is a programming
// error, and one that reached a running cluster as a silently dropped
// declaration would be a surface nobody can find and nobody can audit. The one
// declaration made later is the fields a site declares for a form at run time
// (Form.ExtraFields): CheckExtraFields answers an error rather than a panic,
// and the post it meets is answered failed.
package shopper

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/MemQL/Engine/component/language/parser"
)

// DefaultMaxLength bounds a declared field that names no bound of its own, in
// bytes. A field with no bound at all would leave the cap on the whole body as
// the only limit, and one field could consume it.
const DefaultMaxLength = 4096

// The construct kinds. A form's construct is a builtin: a visitor is nobody,
// whom the Engine refuses every mutation, so it takes Go to write as the app. A
// read's is a builtin, usually, or a query, which finds the rows of a public
// kind alone. A builtin is the usual read because a read almost always has a
// gate a filter cannot express, such as "only while this store's display switch
// is on", and putting the gate in the caller means every future caller has to
// remember it.
const (
	KindBuiltin = "builtin"
	KindQuery   = "query" // reads only
)

// The formats a field may name.
const (
	// FormatSHA256 accepts exactly 64 hexadecimal characters, of either case:
	// a SHA-256 digest as hex.
	FormatSHA256 = "sha256"
	// FormatEmail accepts one email address, judged by IsEmailAddress.
	FormatEmail = "email"
)

// maxEmailAddress is the longest address IsEmailAddress accepts, in bytes.
const maxEmailAddress = 320

// reserved are the names the handler stamps and a request may never supply.
//
// The store is the load-bearing one: it is taken from the binding the request
// arrived through, and a form that could supply its own would let a visitor aim
// a row at a store the site is not on, which is the confusion between preview
// and live that the site's two bindings exist to prevent. The rest are row
// identity and provenance: a caller that can set createdBy can forge one.
var reserved = map[string]string{
	"storeId":       "stamped from the binding the request arrived through",
	"siteId":        "stamped from the site the request arrived on",
	"accountId":     "stamped from the account of the site the request arrived on, for a form that asks for it",
	"sandbox":       "stamped from the host the request arrived on",
	"ownerUserId":   "stamped from the site owner, on whose record the row stays",
	"id":            "the row id, derived server-side",
	"concept":       "a row intrinsic",
	"createdAt":     "a row intrinsic",
	"createdBy":     "a row intrinsic; a caller that can set it can forge provenance",
	"submittedAt":   "stamped from the server clock, never the visitor's",
	"submissionId":  "minted per post and stamped into the construct, so one submission has one id",
	"clientAddress": "the address the sites node saw the request come from, handed to an Evidence form on its context, never posted",
	"userAgent":     "the browser's User-Agent, handed to an Evidence form on its context, never posted",
	"actor":         "a reserved engine root",
	"now":           "a reserved engine root",
	"partition":     "a reserved engine root",
	"config":        "a reserved engine root",
	"trace":         "a reserved engine root",
}

// IsReserved reports whether name is one the handler stamps, so a declaration
// may not offer it and a request may not supply it.
func IsReserved(name string) bool {
	_, ok := reserved[name]
	return ok
}

// namePattern bounds an app or route name. Both are path segments on a public
// origin, so the set is narrower than an identifier needs to be: no dots, no
// hyphens, no encoding to get wrong.
var namePattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,39}$`)

// A declared field's name is written verbatim into the construct's call as an
// argument name (parser.RenderCall encodes values, never names), and the
// reserved names are checked against it as written, so a name with anything
// more in it could say what the check never saw. So it is an identifier of the
// Engine's DSL at v1.0.0-alpha.6, exactly as written, judged by the lexer of
// component/language/parser itself (lexer.go, scanIdentifier): one identifier
// token. A leading digit starts a number instead, and a keyword (in, not, nil,
// where and the rest) is a token of its own that no call accepts as an
// argument's name. The lexer's identifier is wider than a field name may be:
// it takes any Unicode letter or digit, joins a '-' to its neighbours (the
// hazard its own comment records, where a-b is one identifier and a - b a
// subtraction), and joins a '.' or ':' into a path or a concept id. fieldName
// narrows it to the plain shape the parser's rewriter reads a field name in
// (rewriter.go: acceptFieldName for an accept list's entry, argsFieldName for
// an args block's field).
var fieldName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// isFieldName reports whether name may name a declared field: fieldName's
// shape, and one identifier token to the Engine's lexer.
func isFieldName(name string) bool {
	if !fieldName.MatchString(name) {
		return false
	}
	tokens, err := parser.NewLexer(name).Tokenize()
	return err == nil && len(tokens) == 2 && tokens[0].Type == parser.TokenIdentifier &&
		tokens[0].Literal == name && tokens[1].Type == parser.TokenEOF
}

// Field is one field a declared form accepts or a declared read takes as an
// argument.
type Field struct {
	// Name is the form input name and the construct argument name. They are the
	// same on purpose: a mapping layer between them is a place for the two to
	// drift, and the form is authored against this declaration.
	Name string
	// Required refuses the request when the field is absent or blank.
	Required bool
	// MaxLength bounds the value, in bytes. Zero means DefaultMaxLength; there
	// is no unbounded field.
	MaxLength int
	// Enum, when non-empty, is the closed set of accepted values.
	Enum []string
	// Numeric parses the value as an integer before it reaches the construct,
	// so a rating arrives as a number rather than a string.
	Numeric bool
	// Bounded holds a Numeric field's value to Minimum and Maximum, both
	// included. Only a Numeric field may be Bounded.
	Bounded          bool
	Minimum, Maximum int
	// Format, when set, is a named rule the value must meet, checked by the
	// handler before the construct runs and refused as the surface's own
	// invalid: FormatSHA256 or FormatEmail.
	Format string
	// Description is what a guide or an inventory shows.
	Description string
}

// IsEmailAddress reports whether value, trimmed, is one email address: at most
// 320 bytes, exactly one @ with something on each side, and no whitespace.
// Nothing more is judged, no DNS and no list of domains: the rule is that a
// value is shaped like an address, so a link or a customer lookup is never sent
// to text that is not one.
func IsEmailAddress(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" || len(v) > maxEmailAddress || strings.Count(v, "@") != 1 {
		return false
	}
	if strings.IndexFunc(v, unicode.IsSpace) >= 0 {
		return false
	}
	at := strings.IndexByte(v, '@')
	return at > 0 && at < len(v)-1
}

// MatchesFormat reports whether value meets the field's Format; a field with
// none accepts every value.
func (f Field) MatchesFormat(value string) bool {
	switch f.Format {
	case "":
		return true
	case FormatSHA256:
		if len(value) != 64 {
			return false
		}
		for i := 0; i < len(value); i++ {
			c := value[i]
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
		return true
	case FormatEmail:
		return IsEmailAddress(value)
	}
	return false
}

// EffectiveMaxLength resolves the declared bound, in bytes.
func (f Field) EffectiveMaxLength() int {
	if f.MaxLength > 0 {
		return f.MaxLength
	}
	return DefaultMaxLength
}

// Form is one declared write: a plain HTML form post a visitor may make, and
// the construct it writes through.
type Form struct {
	// ContextOnly keeps declared input on the request context. The construct
	// receives server stamps alone and reads the input through PrivateInput.
	ContextOnly bool
	// Enabled makes an optional route unavailable before parsing the request.
	Enabled func() bool
	// App is the declaring app. It is the first path segment.
	App string
	// Name is this form's route name. It is the second path segment, so the
	// route is POST /_memql/forms/<App>/<Name> on the site's own origin.
	Name string
	// Construct is the builtin the accepted fields are passed to. It runs as
	// nobody, on a client's call, so it is never one only the server may call,
	// and none that asks for a role. FormSite tells its handler the site.
	Construct string
	// Kind is KindBuiltin, also when it is left out.
	Kind string
	// Fields is the closed set of accepted inputs, beside any ExtraFields. A
	// field the form posts that neither declares is dropped, not refused: a
	// browser sends what the page contains, and refusing an unexpected input
	// would make every unrelated page edit an error.
	Fields []Field
	// RedirectOK and RedirectError are site-relative paths the 303 names. They
	// are validated, because a redirect target a form could influence would be
	// an open redirect on the site's own origin.
	RedirectOK    string
	RedirectError string
	// Refusals are the codes this form's construct may refuse with by name (see
	// Refusal), beyond those the surface answers itself. The handler
	// forwards a declared code on ?reason= and answers "failed" for anything
	// else, so an app cannot put an arbitrary error on a site's page, only a
	// code the page was written for.
	Refusals []string
	// AcceptsAccount asks the handler to hand the construct the account of the
	// site the form was posted on, as the argument accountId, stamped after the
	// declared fields. A form that does not ask is handed none, and since the
	// name is reserved no posted field can stand in for it.
	AcceptsAccount bool
	// AcceptsSandbox asks the handler to hand the construct whether the form
	// was posted on the site's sandbox host, as the argument sandbox, stamped
	// after the declared fields: true there, false on any other host. A form
	// that does not ask is handed none, and since the name is reserved no
	// posted field can stand in for it.
	AcceptsSandbox bool
	// Evidence asks the handler to put what the request itself says about where
	// it came from on the context the construct runs under (see Evidence), for
	// a construct that records a person's assent. A form that does not ask is
	// given none.
	Evidence bool
	// ExtraFields answers, per request, the fields the request's site declares
	// beyond Fields. It runs as nobody, after Fields have passed, before the
	// construct. What it answers is held to CheckExtraFields, each
	// value then to its own field's rule as a declared field's is, and the
	// values reach the construct as one object argument, ExtraArg: an empty
	// optional value is left out, and with none left there is no ExtraArg. An
	// input neither Fields nor these declare is dropped, as ever. A resolver
	// that fails, or a declaration that breaks a rule, answers failed: it is
	// not the visitor's mistake. The resolver is called on every valid post,
	// concurrently, so it must be safe for concurrent use. Nil, the usual
	// answer, is a form whose fields are Fields alone.
	ExtraFields func(ctx context.Context, exec Executor, site Site) ([]Field, error)
	// Description is what a guide or an inventory shows.
	Description string
}

// ExtraArg is the argument a form's extra fields reach its construct in: one
// object of their values by field name. A form with ExtraFields may not declare
// a field of this name itself.
const ExtraArg = "details"

// CallPrefix is the keyword a construct invocation is written with, for the
// kind of construct it names: "builtin " or "query ". Every call is written
// with its keyword. It lives here because it is a property of the declaration
// and the handler renders both forms and reads.
func CallPrefix(kind string) string {
	if kind == KindQuery {
		return "query "
	}
	return "builtin "
}

// Read is one declared read: a query or builtin a visitor's browser may call
// for data the site renders.
type Read struct {
	// ContextOnly keeps declared input on the request context. The construct
	// receives server stamps alone and reads the input through PrivateInput.
	ContextOnly bool
	// Enabled makes an optional route unavailable before parsing the request.
	Enabled   func() bool
	App       string
	Name      string
	Construct string
	// Kind is KindBuiltin or KindQuery. A builtin answers through a handler
	// registered with AnswersVisitors.
	Kind string
	// Fields are the arguments the caller may supply. storeId is not among them
	// and cannot be: it is stamped, exactly as on a form.
	Fields []Field
	// Refusals are the codes this read's construct may refuse with by name,
	// answered as {"error": code}; see Form.Refusals.
	Refusals []string
	// Private marks a read whose answer depends on a secret argument (a link's
	// token) rather than being the same for everyone. It is answered with
	// Cache-Control: private, no-store and Referrer-Policy: no-referrer,
	// refusals included: a shared cache must not keep one person's answer, and
	// the secret must not leave in a Referer.
	Private bool
	// Stays marks a read that a live website shows: it goes on when the instance no longer has
	// the app. Any other is closed then.
	Stays       bool
	Description string
}

var (
	mu    sync.RWMutex
	forms = map[string]Form{}
	reads = map[string]Read{}
)

func key(app, name string) string {
	return strings.TrimSpace(app) + "/" + strings.TrimSpace(name)
}

// RegisterForm declares a form a visitor may post. It panics on an invalid or
// duplicate declaration: see the package comment on why every refusal is loud.
func RegisterForm(f Form) {
	f.App = strings.TrimSpace(f.App)
	f.Name = strings.TrimSpace(f.Name)
	f.Construct = strings.TrimSpace(f.Construct)
	f.Fields, f.Refusals = cloneFields(f.Fields), slices.Clone(f.Refusals)
	if err := validateRoute(f.App, f.Name, f.Construct, f.Fields); err != nil {
		panic("shopper.RegisterForm: " + err.Error())
	}
	if f.ExtraFields != nil && slices.ContainsFunc(f.Fields, func(field Field) bool { return field.Name == ExtraArg }) {
		panic(fmt.Sprintf("shopper.RegisterForm: %s/%s declares the field %q and takes extra fields, which "+
			"travel in the argument %q. A declared one would let the request supply its own", f.App, f.Name, ExtraArg, ExtraArg))
	}
	if f.Kind == "" {
		f.Kind = KindBuiltin
	}
	if f.Kind != KindBuiltin {
		panic(fmt.Sprintf("shopper.RegisterForm: Kind %q is not %q. A visitor is nobody, "+
			"whom the Engine refuses every mutation", f.Kind, KindBuiltin))
	}
	if err := validateRedirect("RedirectOK", f.RedirectOK); err != nil {
		panic("shopper.RegisterForm: " + err.Error())
	}
	if err := validateRedirect("RedirectError", f.RedirectError); err != nil {
		panic("shopper.RegisterForm: " + err.Error())
	}
	if err := validateRefusals(f.Refusals); err != nil {
		panic("shopper.RegisterForm: " + err.Error())
	}
	k := key(f.App, f.Name)
	mu.Lock()
	defer mu.Unlock()
	if _, taken := forms[k]; taken {
		panic(fmt.Sprintf("shopper.RegisterForm: %q is already declared. A duplicate is "+
			"refused rather than last-wins: the surface a visitor reaches must be readable off "+
			"the declarations, and last-wins makes which one is live depend on init order", k))
	}
	if _, taken := reads[k]; taken {
		panic(fmt.Sprintf("shopper.RegisterForm: %q is already declared as a READ. One "+
			"(app, name) names one route; a form and a read sharing it would differ only by "+
			"HTTP method, which a form author cannot see", k))
	}
	forms[k] = f
}

// RegisterRead declares a read a visitor's browser may make. It panics as
// RegisterForm does.
func RegisterRead(r Read) {
	r.App = strings.TrimSpace(r.App)
	r.Name = strings.TrimSpace(r.Name)
	r.Construct = strings.TrimSpace(r.Construct)
	r.Kind = strings.TrimSpace(r.Kind)
	r.Fields, r.Refusals = cloneFields(r.Fields), slices.Clone(r.Refusals)
	if err := validateRoute(r.App, r.Name, r.Construct, r.Fields); err != nil {
		panic("shopper.RegisterRead: " + err.Error())
	}
	if r.Kind != KindBuiltin && r.Kind != KindQuery {
		panic(fmt.Sprintf("shopper.RegisterRead: Kind %q is neither %q nor %q",
			r.Kind, KindBuiltin, KindQuery))
	}
	if err := validateRefusals(r.Refusals); err != nil {
		panic("shopper.RegisterRead: " + err.Error())
	}
	k := key(r.App, r.Name)
	mu.Lock()
	defer mu.Unlock()
	if _, taken := reads[k]; taken {
		panic(fmt.Sprintf("shopper.RegisterRead: %q is already declared", k))
	}
	if _, taken := forms[k]; taken {
		panic(fmt.Sprintf("shopper.RegisterRead: %q is already declared as a FORM", k))
	}
	reads[k] = r
}

// cloneFields is fields with every slice in it copied. A registration
// validates and keeps its own copy, so a caller that edits its declaration
// afterwards cannot change what was checked.
func cloneFields(fields []Field) []Field {
	out := slices.Clone(fields)
	for i := range out {
		out[i].Enum = slices.Clone(out[i].Enum)
	}
	return out
}

// FormFor resolves a declared form.
func FormFor(app, name string) (Form, bool) {
	mu.RLock()
	defer mu.RUnlock()
	f, ok := forms[key(app, name)]
	return f, ok
}

// ReadFor resolves a declared read.
func ReadFor(app, name string) (Read, bool) {
	mu.RLock()
	defer mu.RUnlock()
	r, ok := reads[key(app, name)]
	return r, ok
}

// Declared names every form, read and page set, in order: "form app/name", "read app/name" and
// "pages app".
func Declared() []string {
	mu.RLock()
	defer mu.RUnlock()
	var names []string
	for name := range forms {
		names = append(names, "form "+name)
	}
	for name := range reads {
		names = append(names, "read "+name)
	}
	for app := range pageSets {
		names = append(names, "pages "+app)
	}
	slices.Sort(names)
	return names
}

// Constructs names what the declared forms and reads run, in order and once each.
func Constructs() []string {
	mu.RLock()
	defer mu.RUnlock()
	var names []string
	for _, f := range forms {
		names = append(names, f.Construct)
	}
	for _, r := range reads {
		names = append(names, r.Construct)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// validateRoute holds the halves a form and a read share.
func validateRoute(app, name, construct string, fields []Field) error {
	if !namePattern.MatchString(app) {
		return fmt.Errorf("App %q is not a single lowerCamelCase path segment (%s)", app, namePattern)
	}
	if !namePattern.MatchString(name) {
		return fmt.Errorf("Name %q is not a single lowerCamelCase path segment (%s)", name, namePattern)
	}
	if construct == "" {
		return fmt.Errorf("%s/%s declares no Construct. A route that names no "+
			"construct is reachable and does nothing", app, name)
	}
	if len(fields) == 0 {
		return fmt.Errorf("%s/%s declares no fields. A declaration with no fields "+
			"accepts nothing, so it is a route nobody can use rather than an open one", app, name)
	}
	seen := map[string]struct{}{}
	for _, f := range fields {
		if err := validateField(app, name, f, seen); err != nil {
			return err
		}
	}
	return nil
}

// validateField holds one field of app/name to the rules every declared field
// meets, a route's own or one a site declares for a form: an identifier, no
// stamped name, declared once (seen holds the names declared before it, and
// gains this one), no negative MaxLength, a known format that is a rule of its own,
// a number or an Enum but not both, bounds on a number only, bounds only on a
// Bounded number, and a minimum no higher than its maximum.
func validateField(app, name string, f Field, seen map[string]struct{}) error {
	fname := f.Name
	if !isFieldName(fname) {
		return fmt.Errorf("%s/%s declares the field %q, which is not an identifier: a letter or '_', "+
			"then letters, digits and '_', and no keyword of the DSL. Its name is written into the "+
			"construct's call exactly as declared", app, name, fname)
	}
	if why, isReserved := reserved[fname]; isReserved {
		return fmt.Errorf("%s/%s declares the field %q, which is stamped server-side: %s. "+
			"A declared one would let the request supply its own", app, name, fname, why)
	}
	if _, dup := seen[fname]; dup {
		return fmt.Errorf("%s/%s declares the field %q twice", app, name, fname)
	}
	seen[fname] = struct{}{}
	if f.MaxLength < 0 {
		return fmt.Errorf("%s/%s declares a negative MaxLength on %q", app, name, fname)
	}
	if f.Format != "" && f.Format != FormatSHA256 && f.Format != FormatEmail {
		return fmt.Errorf("%s/%s declares %q with the format %q; the formats there are %q and %q",
			app, name, fname, f.Format, FormatSHA256, FormatEmail)
	}
	if f.Format != "" && (f.Numeric || len(f.Enum) > 0) {
		return fmt.Errorf("%s/%s declares %q with a format and Numeric or an Enum; a format is a rule "+
			"of its own", app, name, fname)
	}
	if f.Numeric && len(f.Enum) > 0 {
		return fmt.Errorf("%s/%s declares %q as both Numeric and an Enum; Enum members "+
			"are string literals, so the two cannot both hold", app, name, fname)
	}
	if f.Bounded && !f.Numeric {
		return fmt.Errorf("%s/%s declares %q as Bounded but not Numeric; only a number has a "+
			"Minimum and a Maximum", app, name, fname)
	}
	if !f.Bounded && (f.Minimum != 0 || f.Maximum != 0) {
		return fmt.Errorf("%s/%s declares %q with a Minimum or a Maximum without Bounded; bounds count "+
			"only on a Bounded number, so these would be ignored", app, name, fname)
	}
	if f.Minimum > f.Maximum {
		return fmt.Errorf("%s/%s declares %q with a Minimum of %d above its Maximum of %d; no value "+
			"is within both", app, name, fname, f.Minimum, f.Maximum)
	}
	return nil
}

// CheckExtraFields holds the fields a form's site declares beyond the form's
// own to the rules every declared field meets, and three more: an extra field
// is not one of form.Fields, does not take the name ExtraArg, which the extra
// values travel in, and is declared once. The handler checks what a resolver
// answers with it on every post, before anything runs; an app may check a
// declaration with it when the declaration is made, so a broken one is refused
// then rather than on a visitor's post.
func CheckExtraFields(form Form, extra []Field) error {
	own := make(map[string]bool, len(form.Fields))
	for _, f := range form.Fields {
		own[f.Name] = true
	}
	seen := map[string]struct{}{}
	for _, f := range extra {
		if err := validateField(form.App, form.Name, f, seen); err != nil {
			return err
		}
		if own[f.Name] {
			return fmt.Errorf("%s/%s declares the field %q itself, so it cannot be an extra field as well",
				form.App, form.Name, f.Name)
		}
		if f.Name == ExtraArg {
			return fmt.Errorf("%s/%s cannot take an extra field named %q, the argument every extra field "+
				"travels in", form.App, form.Name, f.Name)
		}
	}
	return nil
}

// validateRedirect refuses anything but a site-relative path.
//
// The 303 is the whole point of a form endpoint (a plain form post answers with
// a redirect or the visitor stares at a blank page), so the target is on the
// request's critical path, and one a request could influence would be an open
// redirect on the site's own origin. It is relative, with a leading slash, and
// has no scheme, no authority, no dot-segment, no fragment and no control
// character.
//
// The target is judged exactly as declared, untrimmed, because that is what
// the handler writes into Location. No authority means more than no leading
// "//": a browser reads a backslash as a slash in an http(s) URL and drops a
// tab or a newline, so `/\host/x` and "/<tab>/host/x" both land on another
// host. No fragment, because the handler appends ?reason= and a reason after
// a '#' never reaches the page's query.
func validateRedirect(field, target string) error {
	if target == "" {
		return fmt.Errorf("%s is empty. Declare where the visitor lands; a form post "+
			"that answers no redirect leaves a blank page", field)
	}
	if !strings.HasPrefix(target, "/") {
		return fmt.Errorf("%s = %q is not site-relative. It must begin with '/'", field, target)
	}
	if strings.HasPrefix(target, "//") {
		return fmt.Errorf("%s = %q begins with '//', which a browser reads as a "+
			"protocol-relative URL to another host", field, target)
	}
	if strings.Contains(target, "://") || strings.Contains(target, "..") ||
		strings.ContainsAny(target, `\#`) || hasControlByte(target) {
		return fmt.Errorf("%s = %q must be a plain site-relative path: no scheme, no "+
			"backslash, no dot-segment, no fragment, no control character", field, target)
	}
	return nil
}

// hasControlByte reports whether s holds a control byte: one below 0x20, or
// DEL.
func hasControlByte(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// refusalPattern is a declared code's shape: it rides a query string and keys a
// site's copy, so it is lower_snake and short.
var refusalPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// surfaceReasons are the codes the surface answers itself. An app may not
// declare one: it would make a refusal from the construct indistinguishable
// from the surface's own.
var surfaceReasons = map[string]bool{"invalid": true, "too_large": true, "unavailable": true, "failed": true, reasonClosed: true}

func validateRefusals(codes []string) error {
	seen := map[string]bool{}
	for _, code := range codes {
		if !refusalPattern.MatchString(code) {
			return fmt.Errorf("refusal %q is not a lower_snake code", code)
		}
		if surfaceReasons[code] {
			return fmt.Errorf("refusal %q is one the surface answers itself", code)
		}
		if seen[code] {
			return fmt.Errorf("refusal %q is declared twice", code)
		}
		seen[code] = true
	}
	return nil
}

// Refusal is a refusal a construct may tell a visitor about by name. Code is
// what the site's page keys its copy on. Message stays inside the construct:
// the surface logs only Code and an error class, never Message.
type Refusal struct {
	Code    string
	Message string
}

func (r *Refusal) Error() string {
	if r.Message == "" {
		return "refused: " + r.Code
	}
	return "refused (" + r.Code + "): " + r.Message
}

// NewRefusal builds a named refusal. Wrap it with %w freely: the handler finds
// it with errors.As.
func NewRefusal(code, message string) error {
	return &Refusal{Code: code, Message: message}
}

// RefusalCode reports the refusal err carries when its code is one of declared,
// and false for every other error.
func RefusalCode(err error, declared []string) (string, bool) {
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal == nil {
		return "", false
	}
	for _, code := range declared {
		if code == refusal.Code {
			return code, true
		}
	}
	return "", false
}
