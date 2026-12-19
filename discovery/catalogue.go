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
	Account   = "account"
	Person    = "input"
	Record    = "record"
	Generated = "generated"
	Cursor    = "cursor"
	Placement = "placement"
)

type Target struct{ ID, Placement string }
type Request struct {
	Engine  *memql.MemQLEngine
	Session memql.DiscoverySession
	Target  Target
}
type Check func(context.Context, Request) bool
type App struct {
	ID, Domain, Name, Purpose, Resource, Provider string
	RecordType                                    string
	Placements                                    []string
	Dedicated                                     bool
	// Apps with only a dedicated handler can use its actual authorization verb.
	Verb     string
	Excluded map[string]string
	Check    Check
	Tasks    []Binding
}
type Binding struct {
	Operation, Channel, Subject, Intent, Effect, Shape string
	Inputs                                             map[string]string
	Outputs                                            []string
	RequiresRecord                                     bool
	Check                                              Check
	Confirm                                            bool
	Affects                                            []string
}

// Register is for provider initialization. The node only includes linked apps.
var apps = map[string]App{}

func Register(a App) {
	if a.ID == "" || a.Domain == "" || a.Resource == "" || apps[a.ID].ID != "" {
		panic("invalid or duplicate app registration")
	}
	apps[a.ID] = a
}

type Input struct {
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
type Task struct {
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
type Description struct {
	Summary
	RecordType string   `json:"recordType,omitempty"`
	Placements []string `json:"placements,omitempty"`
	Dedicated  bool     `json:"dedicated,omitempty"`
	Tasks      []Task   `json:"tasks"`
}
type Answer struct {
	Version  int          `json:"version"`
	Revision string       `json:"revision"`
	Apps     []Summary    `json:"apps,omitempty"`
	App      *Description `json:"app,omitempty"`
	Gaps     []Gap        `json:"gaps,omitempty"`
}
type Gap struct {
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
	if b.Subject == "" || b.Intent == "" || b.Effect == "" || b.Shape == "" || len(b.Outputs) == 0 {
		return Task{}, "incomplete task"
	}
	if b.RequiresRecord && (a.RecordType == "" || b.Check == nil) {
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
		ID:      b.Operation + "." + b.Intent,
		Subject: b.Subject, Intent: b.Intent,
		Effect: b.Effect, Shape: b.Shape, Operation: b.Operation,
		Channel: channel,
		Inputs:  []Input{},
		Outputs: b.Outputs, Confirm: b.Confirm,
		Affects: b.Affects,
	}
	seen := map[string]bool{}
	for _, field := range fields {
		if field == nil || field.Name == "" || field.Type == "" || field.Secret || field.Redact || field.Items != nil || len(field.Nested) > 0 || field.Type == "object" || field.Type == "array" || field.Type == "any" {
			return Task{}, "dedicated handler required"
		}
		source := b.Inputs[field.Name]
		switch source {
		case Account, Person, Record, Cursor, Generated, Placement:
		default:
			return Task{}, "missing binding for " + field.Name
		}
		if seen[field.Name] || (source == Record || source == Placement) && !b.RequiresRecord || source == Placement && len(a.Placements) == 0 {
			return Task{}, "invalid record or duplicate binding"
		}
		seen[field.Name] = true
		task.Inputs = append(task.Inputs, Input{
			Name: field.Name, Source: source, Type: field.Type,
			Required: !field.Optional, Choices: field.Enum,
			Description: field.Description, Format: field.Format, Minimum: field.Minimum, Maximum: field.Maximum,
			MaxLength: field.MaxLength, Pattern: field.Pattern})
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
		if op != "appForMe" || !ok || !identifier.MatchString(text) {
			return "", Target{}, memql.ErrInvalidArgument
		}
		switch k {
		case "app":
			id = text
		case "recordId":
			target.ID = text
		case "placement":
			target.Placement = text
		default:
			return "", Target{}, memql.ErrInvalidArgument
		}
	}
	if op == "appForMe" && id == "" || target.Placement != "" && target.ID == "" {
		return "", Target{}, memql.ErrInvalidArgument
	}
	return id, target, nil
}

// Read never reuses a grant or application result across calls. A revision
// identifies a particular answer. It is never evidence of permission.
func Read(ctx context.Context, e *memql.MemQLEngine, op string, args map[string]any) (Answer, error) {
	var denied Answer
	id, target, err := selectTarget(op, args)
	if err != nil {
		return denied, err
	}
	if e == nil {
		return denied, memql.ErrCapabilityNotHeld
	}
	ctx, failures := e.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	s, err := e.DiscoverySession(ctx)
	if err != nil {
		return denied, err
	}
	r := Request{Engine: e, Session: s, Target: target}
	answer := Answer{Version: 1}
	switch op {
	case "appDiscoveryGaps":
		if !s.Account.Primary || (s.Role != auth.RoleDeveloper && s.Role != auth.RoleOwner) || !e.OrganizationCapable(ctx, "", auth.VerbCreate, "construct") {
			return denied, memql.ErrCapabilityNotHeld
		}
		answer.Gaps = report(e)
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
			if !e.OrganizationCapable(ctx, account, verb, a.Resource) {
				continue
			}
			if a.Check != nil && !a.Check(ctx, r) {
				continue
			}
			summary := Summary{a.ID, a.Name, a.Purpose, a.Resource}
			if op == "myApps" {
				answer.Apps = append(answer.Apps, summary)
				continue
			}
			if target.ID != "" && a.RecordType == "" || target.Placement != "" && !slices.Contains(a.Placements, target.Placement) {
				return denied, memql.ErrInvalidArgument
			}
			d := &Description{Summary: summary, RecordType: a.RecordType, Placements: a.Placements, Dedicated: a.Dedicated, Tasks: []Task{}}
			for _, b := range a.Tasks {
				if b.RequiresRecord && target.ID == "" {
					continue
				}
				f, ok := e.DiscoverableFunction(ctx, b.Operation)
				if !ok {
					continue
				}
				task, why := compile(a, b, f)
				if why != "" || b.Check != nil && !b.Check(ctx, r) {
					continue
				}
				d.Tasks = append(d.Tasks, task)
			}
			if a.ID == "identity" && s.Account.Primary {
				offers, err := e.OwnershipOffers(ctx)
				if err != nil {
					return denied, err
				}
				for _, offer := range offers {
					d.Tasks = append(d.Tasks, ownershipTask(offer))
				}
			}
			answer.App = d
		}
		sort.Slice(answer.Apps, func(i, j int) bool { return answer.Apps[i].ID < answer.Apps[j].ID })
		if op == "appForMe" && answer.App == nil {
			return denied, memql.ErrCapabilityNotHeld
		}
	default:
		return denied, memql.ErrInvalidArgument
	}
	if err := failures.Err(); err != nil {
		return denied, err
	}
	if err := ctx.Err(); err != nil {
		return denied, err
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	data, err := json.Marshal([]any{s.Person, s.Account.AccountID, s.Revision, claims["iss"], claims["sid"], target, answer})
	if err != nil {
		return denied, err
	}
	sum := sha256.Sum256(data)
	answer.Revision = hex.EncodeToString(sum[:])
	return answer, nil
}

func report(e *memql.MemQLEngine) []Gap {
	var gaps []Gap
	known := map[string]bool{}
	domains := map[string]App{}
	for _, a := range apps {
		domains[a.Domain] = a
		for _, b := range a.Tasks {
			known[b.Operation] = true
			f, _ := e.Functions().Lookup(b.Operation)
			if _, reason := compile(a, b, f); reason != "" {
				gaps = append(gaps, Gap{a.Domain, b.Operation, reason})
			}
		}
	}
	for _, f := range e.Functions().Snapshot() {
		domain, _, _ := strings.Cut(strings.TrimPrefix(f.Origin, "unified:"), "/")
		a, linked := domains[domain]
		if !linked || known[f.Name] {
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
		gaps = append(gaps, Gap{domain, f.Name, why})
	}
	sort.Slice(gaps, func(i, j int) bool {
		if gaps[i].Domain == gaps[j].Domain {
			return gaps[i].Operation < gaps[j].Operation
		}
		return gaps[i].Domain < gaps[j].Domain
	})
	return gaps
}
