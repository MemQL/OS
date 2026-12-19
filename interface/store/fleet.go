package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/interface/suggest"
	"github.com/MemQL/OS/interface/view"
)

// The interface knows only this optional contract. No Fleet import and no
// plug-in call on the path that draws the initial screen.
type completions interface {
	Ask(context.Context, []byte) ([]byte, error)
	Resolve(context.Context, string, string, string, bool) ([]byte, error)
}

func (s *service) bindFleet(lookup func(string) memql.IntegrationProvider, enabled bool) {
	s.fleet = nil
	if enabled {
		if p := lookup("fleet"); p != nil && p.IntegrationName() == "fleet" {
			s.fleet, _ = p.(completions)
		}
	}
}

type editOptions struct {
	Revision           string
	Look, Kit, Density string
	Looks, Kits        []string
}
type proposedEdit = suggest.Appearance
type pendingEdit struct {
	plugin completions
	ticket string
	before editOptions
}
type previewStatus uint8

const (
	fallback previewStatus = iota
	pending
	suggested
)

var editID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)

func validOptions(options []string, current string) bool {
	if len(options) == 0 || len(options) > 64 || !slices.Contains(options, current) {
		return false
	}
	seen := map[string]bool{}
	for _, id := range options {
		if !editID.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}
func (o editOptions) valid() bool {
	return o.Revision != "" && validOptions(o.Looks, o.Look) && validOptions(o.Kits, o.Kit) && slices.Contains(view.Densities, o.Density)
}
func (o editOptions) matches(other editOptions) bool {
	return o.Revision == other.Revision && o.Look == other.Look && o.Kit == other.Kit && o.Density == other.Density && slices.Equal(o.Looks, other.Looks) && slices.Equal(o.Kits, other.Kits)
}

func (o editOptions) input(text string) suggest.Input {
	return suggest.Input{Current: suggest.Appearance{Look: o.Look, Kit: o.Kit, Density: o.Density}, Looks: o.Looks, Kits: o.Kits, Request: text}
}

// resolve checks the exact shape again on the receiving side. A duplicate
// key or a second value cannot replace the single edit that was checked.
func (o editOptions) resolve(data []byte) (proposedEdit, bool) {
	if !o.valid() || len(data) > 256 {
		return proposedEdit{}, false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	open, e1 := d.Token()
	key, e2 := d.Token()
	value, e3 := d.Token()
	close, e4 := d.Token()
	id, text := value.(string)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || !text || open != json.Delim('{') || key != "edit" || close != json.Delim('}') || d.Decode(new(any)) != io.EOF || id == "keep" {
		return proposedEdit{}, false
	}
	next, ok := suggest.Choices(o.input(""), view.Densities)[id]
	return next, ok
}

// askEdit sends the machine no account or
// revision identifiers. No suggested edit can invoke a persistence method.
func (s *service) askEdit(ctx context.Context, o editOptions, text string) *pendingEdit {
	if s.fleet == nil || !o.valid() || strings.TrimSpace(text) == "" || len(text) > 512 {
		return nil
	}
	prompt, body, schema := suggest.Question(o.input(text), view.Densities)
	req, _ := json.Marshal(map[string]any{
		"purpose": "interface.preview", "reference": fingerprint(o), "size": "small", "machines": "own", "answerWithin": 30,
		"messages": []map[string]string{{"role": "system", "text": prompt}, {"role": "user", "text": string(body)}},
		"schema":   schema,
	})
	data, err := s.fleet.Ask(ctx, req)
	var reply struct{ Ticket, Refused string }
	if err != nil || json.Unmarshal(data, &reply) != nil || reply.Refused != "" || !editID.MatchString(reply.Ticket) {
		return nil
	}
	o.Looks = slices.Clone(o.Looks)
	o.Kits = slices.Clone(o.Kits)
	return &pendingEdit{s.fleet, reply.Ticket, o}
}

// poll is called by the holder of a preview only. Work goes stale when the
// user adjusts the selection, leaves the preview, or loses a catalogue item.
func (p *pendingEdit) poll(ctx context.Context, current editOptions) (proposedEdit, previewStatus) {
	if p == nil || p.ticket == "" {
		return proposedEdit{}, fallback
	}
	if !p.before.matches(current) {
		p.cancel(ctx)
		return proposedEdit{}, fallback
	}
	data, err := p.plugin.Resolve(ctx, p.ticket, "interface.preview", fingerprint(p.before), false)
	var reply struct {
		State, Refused string
		JSON           json.RawMessage
	}
	if err != nil || json.Unmarshal(data, &reply) != nil || reply.Refused != "" {
		p.cancel(ctx)
		return proposedEdit{}, fallback
	}
	if reply.State == "waiting" {
		return proposedEdit{}, pending
	}
	p.ticket = ""
	if next, ok := current.resolve(reply.JSON); reply.State == "done" && ok {
		return next, suggested
	}
	return proposedEdit{}, fallback
}
func (p *pendingEdit) cancel(ctx context.Context) {
	if p != nil && p.ticket != "" {
		_, _ = p.plugin.Resolve(ctx, p.ticket, "interface.preview", fingerprint(p.before), true)
		p.ticket = ""
	}
}

// The reference stays on the instance. It binds a ticket to a particular
// draft and catalogue without requiring sticky routing or a local job map.
func fingerprint(values ...any) string {
	data, _ := json.Marshal(values)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *service) canPreview(ctx context.Context, account string) bool {
	if s.fleet == nil {
		return false
	}
	p, ok := s.people.(interface{ CallAccount(context.Context) string })
	if !ok {
		return false
	}
	current, err := fullAccount(p.CallAccount(ctx))
	return err == nil && current == account && s.people.OrganizationCapable(ctx, account, "execute", "app:fleet/inference")
}

type previewResult struct {
	State  string        `json:"state"`
	Ticket string        `json:"ticket,omitempty"`
	Choice *proposedEdit `json:"choice,omitempty"`
}

var previewHandle = regexp.MustCompile(`^([1-9][0-9]{0,19})\.([a-f0-9]{64})$`)

func (s *service) preview(ctx context.Context, args map[string]any) (previewResult, error) {
	off := previewResult{State: "unavailable"}
	ctx, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	row, err := s.ownLook(ctx, opLookRead, args)
	if err != nil {
		return off, err
	}
	if row.PreviewRevision == "" {
		return off, nil
	}
	o := editOptions{Revision: row.PreviewRevision, Look: text(args, "look"), Kit: text(args, "kit"), Density: text(args, "density"), Looks: lookIDs()}
	for _, k := range row.Kits {
		o.Kits = append(o.Kits, k.ID)
	}
	fresh := o.valid() && text(args, "revision") == o.Revision
	action := text(args, "action")
	switch action {
	case "ask":
		raw := text(args, "instruction")
		if !fresh || len(raw) > 683 || text(args, "ticket") != "" {
			return off, nil
		}
		b, err := base64.RawURLEncoding.Strict().DecodeString(raw)
		if err != nil || !utf8.Valid(b) {
			return off, nil
		}
		p := s.askEdit(ctx, o, strings.TrimSpace(string(b)))
		if p == nil {
			return off, nil
		}
		return previewResult{State: "waiting", Ticket: p.ticket + "." + fingerprint(o)}, nil
	case "poll", "cancel":
		handle := previewHandle.FindStringSubmatch(text(args, "ticket"))
		if handle == nil || text(args, "instruction") != "" {
			return off, nil
		}
		if action == "cancel" || !fresh || fingerprint(o) != handle[2] {
			_, _ = s.fleet.Resolve(ctx, handle[1], "interface.preview", handle[2], true)
			return off, nil
		}
		p := pendingEdit{s.fleet, handle[1], o}
		result, status := p.poll(ctx, o)
		switch status {
		case pending:
			return previewResult{State: "waiting"}, nil
		case suggested:
			return previewResult{State: "suggested", Choice: &result}, nil
		}
	}
	return off, nil
}

func (o ownLook) revision(account, stamp string) string {
	return fingerprint(account, stamp, o.Effective, o.Kits, lookIDs())
}
