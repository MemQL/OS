// Package discovery joins provider-declared tasks to current Engine contracts.
// A binding says what an operation does and where its inputs come from. It
// cannot authorize execution, grant access, or specify a screen.
package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

const (
	// Adapter operands are handled exclusively by a reviewed provider.
	// They can never become generic form inputs.
	Adapter   = "adapter"
	Account   = "account"
	Person    = "input"
	Record    = "record"
	Generated = "generated"
	Fixed     = "fixed"
	Previous  = "previous"
	Cursor    = "cursor"
	Placement = "placement"
)

type Target struct{ ID, Kind, Placement, Section, Selection string }
type Request struct {
	Engine  *memql.MemQLEngine
	Session memql.DiscoverySession
	Target  Target
	Facts   any // provider-private, valid only for this request
}
type Check func(context.Context, Request) bool

// A variant narrows a reviewed contract. Only the provider can supply fixed
// operands. Values derived from a previous call stay out of generic forms.
type Variant struct {
	Intent, Effect string
	Fixed          map[string]any
	Choices        map[string][]any
	Omit, Require  []string
}
type App struct {
	Protected                                     []Protected
	ValidRecord                                   func(string) bool
	RecordTypes                                   []string
	Sections                                      bool
	Inspect                                       func(context.Context, Request) any
	ID, Domain, Name, Purpose, Resource, Provider string
	RecordType                                    string
	Placements                                    []string
	Dedicated                                     bool
	// OnTeam is the purpose where places decide, when it is another one there.
	OnTeam string
	// Apps with only a dedicated handler can use its actual authorization verb.
	Verb string
	// Opens says, where places decide, who is offered an app whose Resource belongs to another
	// one, or that is more than one permission's.
	Opens    Check
	Excluded map[string]string
	Check    Check
	Tasks    []Binding
}

// Endpoint pins a dedicated handler to its declared authority. A new
// method under the same provider cannot inherit a reviewed presentation.
type Endpoint struct{ Method, Verb, Resource string }

func (ep Endpoint) matchesAuthority(provider string, f *memql.Function) bool {
	if f == nil || !f.IsBuiltin() || !f.Enabled || f.ServerOnly || ep.Method == "" || ep.Verb == "" || ep.Resource == "" ||
		f.Executor != "integration."+provider+"."+ep.Method || f.RequiresCapability.Verb != ep.Verb || f.RequiresCapability.Resource != ep.Resource {
		return false
	}
	return true
}

func (ep Endpoint) Matches(provider string, f *memql.Function) bool {
	if !ep.matchesAuthority(provider, f) {
		return false
	}
	args := f.BuiltinArgs
	return args != nil && args.Profile == memql.BuiltinArgProfileObject && args.StringKey == "" && args.AdditionalProperties != nil && !*args.AdditionalProperties
}

type Binding struct {
	Endpoint *Endpoint
	Form     *Form
	// Offered opens the task to assistants. Without it no assistant may use it.
	Offered *Offered
	// OptionalPrevious names a verified optional string from an earlier
	// result that only some installed versions of the contract accept.
	OptionalPrevious string
	// OmitRedacted names one optional private filter handled only by the
	// provider's own list view. Never describe it, even as a previous result.
	OmitRedacted string
	// PrivateFields is the exact set of redacted arguments handled only by
	// the confirmed provider form. Never publish them as discovery operands.
	PrivateFields []string
	// Adapter names the exact provider method for structured operands.
	// If supplied, the task is never sent through the generic builtin channel.
	Adapter                                            string
	RecordType                                         string
	Variants                                           func(context.Context, Request) []Variant
	Operation, Channel, Subject, Intent, Effect, Shape string
	Inputs                                             map[string]string
	Outputs                                            []string
	RequiresRecord                                     bool
	// ByRole marks what goes by roles and groups alone. Where places decide that is refused,
	// and nobody is offered it.
	ByRole bool
	// OnTeam marks what goes by places, and is there only where they decide.
	OnTeam  bool
	Check   Check
	Confirm bool
	Affects []string
}

func (a App) purpose() string {
	if a.OnTeam != "" && !NeedsDataRight() {
		return a.OnTeam
	}
	return a.Purpose
}

// elsewhere says that a task goes by what does not decide here.
func (b Binding) elsewhere() bool {
	return b.ByRole && !NeedsDataRight() || b.OnTeam && NeedsDataRight()
}

// Register is for provider initialization. The node only includes linked apps.
var (
	apps  = map[string]App{}
	order []string // the apps' ids as they registered
)

func Register(a App) {
	validateProtected(a)
	validateOffered(a)
	if a.ID == "" || a.Domain == "" || a.Resource == "" || apps[a.ID].ID != "" {
		panic("invalid or duplicate app registration")
	}
	apps[a.ID] = a
	order = append(order, a.ID)
}

type Input struct {
	Value       any      `json:"value,omitempty"`
	Name        string   `json:"name"`
	Source      string   `json:"source"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Description string   `json:"description,omitempty"`
	Choices     []any    `json:"choices,omitempty"`
	Format      string   `json:"format,omitempty"`
	MaxLength   int      `json:"maxLength,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
}

// InputOf is a task's input: what the operation declares of it, and where its
// app says the value comes from.
func InputOf(field *memql.FunctionArgsField, source string) Input {
	return Input{
		Name: field.Name, Source: source, Type: field.Type,
		Required: !field.Optional, Choices: field.Enum,
		Description: field.Description, Format: field.Format, Minimum: field.Minimum, Maximum: field.Maximum,
		MaxLength: field.MaxLength, Pattern: field.Pattern}
}

type Task struct {
	// Retain the installed DSL for server-side projections only.
	Documentation string `json:"-"`
	// Fields documents permitted outputs from the operation's own concept.
	Fields []FieldDoc `json:"-"`

	Label     string   `json:"label,omitempty"`
	Adapter   string   `json:"adapter,omitempty"`
	ID        string   `json:"id"`
	Subject   string   `json:"subject"`
	Intent    string   `json:"intent"`
	Effect    string   `json:"effect"`
	Channel   string   `json:"channel"`
	Operation string   `json:"operation"`
	Shape     string   `json:"shape"`
	Inputs    []Input  `json:"inputs"`
	Outputs   []string `json:"outputs"`
	Confirm   bool     `json:"confirm,omitempty"`
	Affects   []string `json:"affects,omitempty"`
}
type Summary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Purpose  string `json:"purpose"`
	Resource string `json:"resource"`
}

// OwnerRole describes an assignment, never a person's name or identifier.
type OwnerRole struct {
	Subject string `json:"subject"`
	Label   string `json:"label"`
}
type Description struct {
	OwnerRoles    []OwnerRole `json:"ownerRoles,omitempty"`
	OwnerRevision string      `json:"ownerRevision,omitempty"`
	Workflows     []Workflow  `json:"workflows,omitempty"`
	RecordTypes   []string    `json:"recordTypes,omitempty"`
	Summary
	RecordType string   `json:"recordType,omitempty"`
	Placements []string `json:"placements,omitempty"`
	Dedicated  bool     `json:"dedicated,omitempty"`
	Tasks      []Task   `json:"tasks"`
	// WithRecord has, for an assistant that names no record, the operations its person may
	// ask for with one. It is nil where places don't decide.
	WithRecord []string `json:"withRecord,omitzero"`
}
type Answer struct {
	// Scope stays stable across destinations and changes with the verified
	// session, account or grants. It is a cache boundary, never authority.
	Scope    string       `json:"scope"`
	Reviewed []string     `json:"reviewed,omitempty"`
	Version  int          `json:"version"`
	Revision string       `json:"revision"`
	Apps     []Summary    `json:"apps,omitempty"`
	App      *Description `json:"app,omitempty"`
	Gaps     []Gap        `json:"gaps,omitempty"`
}
type Gap struct {
	Through   string `json:"through,omitempty"`
	Boundary  string `json:"boundary,omitempty"`
	Audience  string `json:"audience"`
	Via       string `json:"via"`
	Domain    string `json:"domain"`
	Operation string `json:"operation"`
	Reason    string `json:"reason"`
}

func compile(a App, b Binding, f *memql.Function) (Task, string) {
	if f == nil || f.Name != b.Operation || !strings.HasPrefix(f.Origin, "unified:"+a.Domain+"/") {
		return Task{}, "unregistered operation"
	}
	if !f.Enabled || f.ServerOnly {
		return Task{}, "internal or disabled"
	}
	if !checkedHandler(a, b.Operation, f) {
		return Task{}, "reviewed handler changed"
	}
	if b.Endpoint != nil {
		if b.Form != nil || b.Channel != "builtin" || !b.Endpoint.Matches(a.Provider, f) {
			return Task{}, "reviewed handler changed"
		}
		if b.Effect == "" {
			b.Effect = strings.TrimSpace(f.Description)
		}
	}
	if b.Subject == "" || b.Intent == "" || b.Effect == "" || b.Shape == "" || len(b.Outputs) == 0 {
		return Task{}, "incomplete task"
	}
	if b.RequiresRecord && (a.RecordType == "" || b.Check == nil && b.Variants == nil) {
		return Task{}, "missing record policy"
	}
	var fields []*memql.FunctionArgsField
	channel := f.FunctionKind
	if f.IsBuiltin() {
		channel = "builtin"
		if f.RequiresCapability.Resource == "" || f.RequiresCapability.Verb == "" || !strings.HasPrefix(f.Executor, "integration."+a.Provider+".") {
			return Task{}, "missing provider or capability"
		}
		if f.BuiltinArgs == nil {
			return Task{}, "missing contract"
		}
		fields = f.BuiltinArgs.Fields
	} else if f.FunctionKind == "query" || f.FunctionKind == "mutation" {
		if f.ArgsSchema != nil {
			fields = f.ArgsSchema.Fields
		}
	} else {
		return Task{}, "unsupported channel"
	}
	if channel != b.Channel {
		return Task{}, "operation channel changed"
	}
	task := Task{
		Documentation: f.Description,

		ID:      b.Operation + "." + b.Intent,
		Subject: b.Subject, Intent: b.Intent,
		Effect: b.Effect, Shape: b.Shape, Operation: b.Operation,
		Channel: channel,
		Inputs:  []Input{},
		Outputs: b.Outputs, Confirm: b.Confirm,
		Affects: b.Affects,
	}
	if b.Adapter != "" {
		if channel != "builtin" || !identifier.MatchString(b.Adapter) || f.Executor != "integration."+a.Provider+"."+b.Adapter {
			return Task{}, "unverified adapter"
		}
		task.Channel = Adapter
		task.Adapter = a.ID + "." + b.Adapter
	}
	seen := map[string]bool{}
	omitted := false
	private := map[string]bool{}
	for _, field := range fields {
		if field != nil && slices.Contains(b.PrivateFields, field.Name) {
			_, bound := b.Inputs[field.Name]
			if private[field.Name] || bound || field.Name == "" || field.Name == b.OptionalPrevious || field.Name == b.OmitRedacted || !b.Confirm || b.Endpoint == nil || !field.Optional || !field.Redact || field.Secret || field.Type != "string" || field.Items != nil || len(field.Nested) != 0 {
				return Task{}, "invalid protected field"
			}
			private[field.Name] = true
			continue
		}
		if field != nil && b.OmitRedacted != "" && field.Name == b.OmitRedacted {
			_, bound := b.Inputs[field.Name]
			if omitted || bound || field.Name == b.OptionalPrevious || channel != "builtin" || f.RequiresCapability.Verb != "read" || !field.Redact || !field.Optional || field.Secret || field.Type != "string" || field.Items != nil || len(field.Nested) != 0 {
				return Task{}, "invalid private filter"
			}
			omitted = true
			continue
		}
		if field == nil || field.Name == "" || field.Type == "" || field.Secret || field.Redact || field.Items != nil || len(field.Nested) > 0 || field.Type == "array" || field.Type == "any" {
			return Task{}, "dedicated handler required"
		}
		source := b.Inputs[field.Name]
		if field.Name == b.OptionalPrevious {
			if source != "" || !field.Optional || field.Type != "string" {
				return Task{}, "invalid previous result binding"
			}
			source = Previous
		}
		if field.Type == "object" && (source != Adapter || b.Adapter == "") || source == Adapter && (field.Type != "object" || b.Adapter == "") {
			return Task{}, "dedicated handler required"
		}
		switch source {
		case Account, Person, Record, Cursor, Generated, Placement, Fixed, Previous, Adapter:
		default:
			return Task{}, "missing binding for " + field.Name
		}
		if seen[field.Name] || (source == Record || source == Placement) && !b.RequiresRecord || source == Placement && len(a.Placements) == 0 {
			return Task{}, "invalid record or duplicate binding"
		}
		seen[field.Name] = true
		task.Inputs = append(task.Inputs, InputOf(field, source))
	}
	if len(private) != len(b.PrivateFields) {
		return Task{}, "protected fields changed"
	}
	if seen[b.OptionalPrevious] {
		delete(seen, b.OptionalPrevious)
	}
	if len(seen) != len(b.Inputs) {
		return Task{}, "stale binding"
	}
	return task, ""
}

var identifier = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

func selectTarget(op string, args map[string]any) (string, Target, error) {
	var id string
	var target Target
	for k, v := range args {
		text, ok := v.(string)
		if op != "appForMe" || !ok || !identifier.MatchString(text) && !(k == "recordId" && len(text) > 0 && len(text) <= 128) {
			return "", Target{}, memql.ErrInvalidArgument
		}
		switch k {
		case "app":
			id = text
		case "recordId":
			target.ID = text
		case "section":
			target.Section = text
		case "selection":
			target.Selection = text
		case "recordType":
			target.Kind = text
		case "placement":
			target.Placement = text
		default:
			return "", Target{}, memql.ErrInvalidArgument
		}
	}
	if op == "appForMe" && id == "" || (target.Placement != "" || target.Kind != "" || target.Section != "") && target.ID == "" || target.Selection != "" && target.Section == "" {
		return "", Target{}, memql.ErrInvalidArgument
	}
	return id, target, nil
}

// Read never reuses a grant or application result across calls. A revision
// identifies a particular answer. It is never evidence of permission.
func Read(ctx context.Context, e *memql.MemQLEngine, op string, args map[string]any) (result Answer, err error) {
	var denied Answer
	id, target, err := selectTarget(op, args)
	if err != nil {
		return denied, err
	}
	if e == nil {
		return denied, memql.ErrCapabilityNotHeld
	}
	ctx, failures := e.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	defer func() { result, err = answered(ctx, failures, result, err) }()
	ctx = Asking(ctx)
	s, err := e.DiscoverySession(ctx)
	NoteReadFailure(ctx, err)
	if err != nil {
		return denied, err
	}
	r := Request{Engine: e, Session: s, Target: target}
	answer := Answer{Version: 1}
	switch op {
	case "appDiscoveryGaps":
		// Where places decide the right is the Owner's and the Manager's.
		technical := ByPlace(func() bool { return s.Role == auth.RoleDeveloper || s.Role == auth.RoleOwner }, func() bool { return true })
		if !s.Account.Primary || !technical || !e.OrganizationCapable(ctx, "", auth.VerbCreate, "construct") {
			return denied, memql.ErrCapabilityNotHeld
		}
		answer.Gaps, answer.Reviewed = report(e)
	case "myApps", "appForMe":
		account := s.Account.AccountID
		content := e.MayAccessAccountContent(ctx, account)
		for key, a := range apps {
			if id != "" && id != key {
				continue
			}
			if a.Provider != "" && e.IntegrationByName(a.Provider) == nil {
				continue
			}
			if a.ID != "identity" && !content {
				continue
			}
			verb := a.Verb
			if verb == "" {
				verb = auth.VerbRead
			}
			byResource := func() bool { return e.OrganizationCapable(ctx, account, verb, a.Resource) }
			if !ByPlace(byResource, func() bool { return a.Opens == nil && byResource() || a.Opens != nil && a.Opens(ctx, r) }) {
				continue
			}
			if a.Check != nil && !a.Check(ctx, r) {
				continue
			}
			summary := Summary{a.ID, a.Name, a.purpose(), a.Resource}
			if op == "myApps" {
				answer.Apps = append(answer.Apps, summary)
				continue
			}
			if target.ID != "" {
				valid := a.ValidRecord
				if valid == nil {
					valid = identifier.MatchString
				}
				if a.RecordType == "" || !valid(target.ID) {
					return denied, memql.ErrInvalidArgument
				}
			}
			if target.Placement != "" && !slices.Contains(a.Placements, target.Placement) {
				return denied, memql.ErrInvalidArgument
			}
			if target.Section != "" && !a.Sections {
				return denied, memql.ErrInvalidArgument
			}
			if target.Kind == "" {
				r.Target.Kind = a.RecordType
			} else if target.Kind != a.RecordType && !slices.Contains(a.RecordTypes, target.Kind) {
				return denied, memql.ErrInvalidArgument
			}
			// The facts are about the selected record. Those of an app without
			// records are what its entries go by together.
			if a.Inspect != nil && (target.ID != "" || a.RecordType == "") {
				r.Facts = a.Inspect(ctx, r)
			}
			d := &Description{RecordTypes: a.RecordTypes, Summary: summary, RecordType: a.RecordType, Placements: a.Placements, Dedicated: a.Dedicated, Tasks: []Task{}}
			if _, assistant := auth.AssistantSession(ctx); assistant && target.ID == "" && !NeedsDataRight() {
				d.WithRecord = []string{}
			}
			for _, b := range a.Tasks {
				if b.elsewhere() {
					continue
				}
				kind := b.RecordType
				if kind == "" {
					kind = a.RecordType
				}
				if b.RequiresRecord && (target.ID == "" || kind != r.Target.Kind) {
					if d.WithRecord != nil && b.Offered != nil && !slices.Contains(d.WithRecord, b.Operation) {
						if _, ok := e.DiscoverableFunction(ctx, b.Operation); ok {
							d.WithRecord = append(d.WithRecord, b.Operation)
						}
					}
					continue
				}
				f, ok := e.DiscoverableFunction(ctx, b.Operation)
				if !ok {
					continue
				}
				task, why := compileInstalled(a, b, f, e.Concepts())
				if why != "" || b.Check != nil && !b.Check(ctx, r) {
					continue
				}
				variants := []Variant{{}}
				if b.Variants != nil {
					variants = b.Variants(ctx, r)
				}
				for _, v := range variants {
					if narrowed, ok := narrow(task, v); ok {
						d.Tasks = append(d.Tasks, narrowed)
					}
				}
			}
			if a.ID == "identity" {
				accountTasks, err := sessionTasks(ctx, r)
				if err != nil {
					return denied, err
				}
				d.Tasks = append(d.Tasks, accountTasks...)
			}
			// Who owns the instance is for the person alone to act on, so the
			// Engine refuses their assistant the plan. Asking would refuse the
			// whole app; the rest of it is the assistant's to be told.
			_, assistant := auth.AssistantSession(ctx)
			if a.ID == "identity" && s.Account.Primary && !assistant {
				plan, err := e.OwnershipPlan(ctx)
				if err != nil {
					return denied, err
				}
				if plan.Revision != "" {
					if !bindOwnership(e, d, plan) {
						return denied, memql.ErrCapabilityNotHeld
					}
				}
			}
			d.Workflows = workflows(ctx, a, r)
			answer.App = d
		}
		sort.Slice(answer.Apps, func(i, j int) bool { return answer.Apps[i].ID < answer.Apps[j].ID })
		if op == "appForMe" && answer.App == nil {
			if err := NotThere(auth.AppOfResource(apps[id].Resource)); err != nil {
				return denied, err
			}
		}
		if op == "appForMe" && answer.App == nil {
			return denied, memql.ErrCapabilityNotHeld
		}
	default:
		return denied, memql.ErrInvalidArgument
	}
	if err := ctx.Err(); err != nil {
		return denied, err
	}
	// The Engine's revision covers every right that the person holds, and so what is ticked
	// for them.
	claims, _ := auth.ClaimsFromContext(ctx)
	identity, err := json.Marshal([]any{"navigation-v1", s.Person, s.Account.AccountID, s.Account.Role, s.Role, s.Revision, claims["iss"], claims["sid"]})
	if err != nil {
		return denied, err
	}
	scope := sha256.Sum256(identity)
	answer.Scope = hex.EncodeToString(scope[:])
	data, err := json.Marshal([]any{target, answer})
	if err != nil {
		return denied, err
	}
	sum := sha256.Sum256(data)
	answer.Revision = hex.EncodeToString(sum[:])
	return answer, nil
}

func report(e *memql.MemQLEngine) ([]Gap, []string) {
	var reviewed []string
	var gaps []Gap
	known := map[string]bool{}
	rejected := map[string]bool{}
	domains := map[string]App{}
	for _, a := range apps {
		domains[a.Domain] = a
		for _, b := range a.Tasks {
			known[b.Operation] = true
			f, _ := e.Functions().Lookup(b.Operation)
			if _, reason := compileInstalled(a, b, f, e.Concepts()); reason != "" && !rejected[b.Operation] {
				rejected[b.Operation] = true
				gaps = append(gaps, gap(a.Domain, b.Operation, reason))
			}
		}
	}
	for _, f := range e.Functions().Snapshot() {
		domain, _, _ := strings.Cut(strings.TrimPrefix(f.Origin, "unified:"), "/")
		a, linked := domains[domain]
		if known[f.Name] {
			if !rejected[f.Name] {
				reviewed = append(reviewed, f.Name)
			}
			continue
		}
		if !linked {
			continue
		}
		why := "unreviewed task"
		switch {
		case f.ServerOnly || !f.Enabled:
			why = "internal or disabled"
		case a.Excluded[f.Name] != "":
			why = a.Excluded[f.Name]
		case f.FunctionKind == "logic":
			why = "internal logic"
		case f.IsBuiltin() && f.RequiresCapability.Resource == "":
			why = "no declared app capability"
		}
		if f.BuiltinArgs != nil {
			for _, arg := range f.BuiltinArgs.Fields {
				if arg != nil && arg.Secret {
					why = "dedicated handler required"
				}
			}
		}
		gaps = append(gaps, gap(domain, f.Name, why))
	}
	sort.Slice(gaps, func(i, j int) bool {
		if gaps[i].Domain == gaps[j].Domain {
			return gaps[i].Operation < gaps[j].Operation
		}
		return gaps[i].Domain < gaps[j].Domain
	})
	sort.Strings(reviewed)
	for i, g := range gaps {
		if g.Through != "" && (!known[g.Through] || rejected[g.Through]) {
			gaps[i].Reason = "missing projection"
			gaps[i].Via = "review required"
		}
		for _, entry := range domains[g.Domain].Protected {
			if slices.Contains(strings.Fields(entry.Operations), g.Operation) {
				gaps[i].Boundary = domains[g.Domain].ID + "." + entry.ID
			}
		}
	}
	return gaps, reviewed
}
