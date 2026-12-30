// Package screen describes a generated screen: its contents (the words and
// steps it shows), its arrangement (where each part sits and the options it is
// drawn with), the normal form of an arrangement, the six checks a version
// passes before it is kept, and the id that names a version.
package screen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"unicode/utf8"
)

// Format is the version of contents and arrangements this package reads.
const Format = 1

// The limits on contents.
const (
	maxContentsBytes = 32 * 1024
	maxSteps         = 16
	maxNotices       = 8
	maxFields        = 6
	maxActions       = 4
	maxPageActions   = 5
	maxTitle         = 80
	maxLead          = 240
	maxActionLabel   = 40
	maxFieldLabel    = 60
	maxHint          = 120
	maxNotice        = 240
	maxWord          = 40
	maxFacts         = 8
	maxFactLabel     = 60
	maxListLabel     = 80
	maxPieceLabel    = 80
	maxEmpty         = 240
	minOptions       = 2
	maxOptions       = 8
	maxOptionLabel   = 40
)

var (
	idPattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	screenPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}/[a-z][a-z0-9-]{0,39}$`)
	doesPattern   = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,39}$`)

	tones   = []string{"info", "problem", "refusal", "success"}
	kinds   = []string{"text", "email", "code", "choice", "multiline"}
	weights = []string{"primary", "secondary", "quiet"}
)

// Contents are what a screen says and offers, step by step. One arrangement
// serves every step.
type Contents struct {
	Format       int               `json:"format"`
	Screen       string            `json:"screen"`
	BeforeSignIn bool              `json:"beforeSignIn,omitempty"`
	Words        map[string]string `json:"words,omitempty"`
	Steps        []Step            `json:"steps"`
}

// Step is one state of a screen. It has at most one piece of each role.
type Step struct {
	ID         string      `json:"id"`
	Busy       bool        `json:"busy,omitempty"`
	Title      string      `json:"title"`
	Lead       string      `json:"lead,omitempty"`
	Facts      []Fact      `json:"facts,omitempty"` // at most 8
	Notices    []Notice    `json:"notices,omitempty"`
	Fields     []Field     `json:"fields,omitempty"`
	Submit     string      `json:"submit,omitempty"` // step action id, defaults to the primary action
	Actions    []Action    `json:"actions,omitempty"`
	Collection *Collection `json:"collection,omitempty"`
	Figures    *Piece      `json:"figures,omitempty"`  // counters and charts
	Shares     *Piece      `json:"shares,omitempty"`   // shares of a whole
	Calendar   *Piece      `json:"calendar,omitempty"` // events in time
	Links      *Piece      `json:"links,omitempty"`    // things and how they connect
	Process    *Piece      `json:"process,omitempty"`  // steps and what follows each
	Groups     *Piece      `json:"groups,omitempty"`   // people in groups, moved by a person
}

// Piece is a part of a step drawn from data the flow hands it: figures,
// shares, a calendar, links, a process or groups. The contents name it and
// say what it reads with no data; the flow supplies the data.
type Piece struct {
	ID    string `json:"id"`
	Label string `json:"label"`          // its heading, at most 80 characters
	Empty string `json:"empty"`          // with no data, at most 240
	Does  string `json:"does,omitempty"` // groups only, and required there: what the flow does when a person is moved
}

// PieceWords gives, for each role of a piece, the words the contents must
// hold when a step has that piece: its drawing writes no word of its own, as
// a notice quotes its reference under the word reference.
var PieceWords = map[Role][]string{
	// table opens the table under a chart; when heads its column of times;
	// before names the period before, its dashed line and its column; change
	// heads the change against it; period labels the control for the
	// period, whose choices are day (24 hours), week (7 days) and month (30
	// days).
	RoleFigures: {"table", "when", "before", "change", "period", "day", "week", "month"},
	// part and share head the table's columns; other names what is folded
	// into the last part.
	RoleShares: {"table", "part", "share", "before", "other"},
	// table opens the agenda under a picture; now marks the time; more
	// counts what a full day leaves out ("3 more"); all-day marks an event
	// of a whole day.
	RoleCalendar: {"table", "now", "more", "all-day"},
	RoleLinks:    {"table", "from", "to", "link"},
	RoleProcess:  {"table", "step", "then"},
	// none is the choice of no group; group and person head the table.
	RoleGroups: {"none", "group", "person"},
}

// pieceAt returns where the step keeps its piece of the role, or nil for a
// role that is not a piece's.
func (s *Step) pieceAt(r Role) **Piece {
	switch r {
	case RoleFigures:
		return &s.Figures
	case RoleShares:
		return &s.Shares
	case RoleCalendar:
		return &s.Calendar
	case RoleLinks:
		return &s.Links
	case RoleProcess:
		return &s.Process
	case RoleGroups:
		return &s.Groups
	}
	return nil
}

// Fact is a labelled value. The flow supplies the value.
type Fact struct {
	Format string `json:"format,omitempty"` // "code" groups a short value for transcription.
	ID     string `json:"id"`
	Label  string `json:"label"` // at most 60 characters
}

// Collection is a list of items. The flow supplies the items; the contents
// name the list, say what an empty one reads, and give each item's actions.
type Collection struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`             // at most 80 characters
	Empty   string   `json:"empty"`             // at most 240 characters
	Actions []Action `json:"actions,omitempty"` // at most 4, none primary
}

// Notice is a message a step may show. Tone is info, problem, refusal or success. A refusal is
// read out at once, as a problem is, and has no colour of its own.
type Notice struct {
	ID   string `json:"id"`
	Tone string `json:"tone"`
	Text string `json:"text"`
}

// Field is a text box, or a pick among options. Kind is text, email, code,
// multiline or choice. Only a choice has options or does.
type Field struct {
	ID         string        `json:"id"`
	Label      string        `json:"label"`
	Kind       string        `json:"kind"`
	Required   bool          `json:"required"`
	Validation string        `json:"validation,omitempty"` // optional named text constraint, never executable input
	Autofill   string        `json:"autofill,omitempty"`
	Hint       string        `json:"hint,omitempty"`
	Options    []FieldOption `json:"options,omitempty"` // none, or 2 to 8; with none the flow supplies them
	Does       string        `json:"does,omitempty"`    // what the flow does when the pick changes
}

// FieldOption is one option of a choice.
type FieldOption struct {
	ID    string `json:"id"`
	Label string `json:"label"` // at most 40 characters
}

// Action is a button. Weight is primary, secondary or quiet; Does names what
// the flow does when it is pressed. Toggle marks an action that is on or
// off, such as a like; only a collection's action may be one.
type Action struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Weight string `json:"weight"`
	Does   string `json:"does"`
	Toggle bool   `json:"toggle,omitempty"`
}

// Clone returns a copy of the contents that shares no map, slice or pointer
// with them.
func (c Contents) Clone() Contents {
	c.Words = maps.Clone(c.Words)
	c.Steps = slices.Clone(c.Steps)
	for i := range c.Steps {
		s := &c.Steps[i]
		s.Facts = slices.Clone(s.Facts)
		s.Notices = slices.Clone(s.Notices)
		s.Fields = slices.Clone(s.Fields)
		for j := range s.Fields {
			s.Fields[j].Options = slices.Clone(s.Fields[j].Options)
		}
		s.Actions = slices.Clone(s.Actions)
		if s.Collection != nil {
			list := *s.Collection
			list.Actions = slices.Clone(list.Actions)
			s.Collection = &list
		}
		for _, r := range PieceRoles {
			if p := s.pieceAt(r); *p != nil {
				piece := **p
				*p = &piece
			}
		}
	}
	return c
}

// ParseContents reads contents strictly: unknown fields, data after the
// contents and more than 32 KiB are refused. It does not check them.
func ParseContents(data []byte) (Contents, error) {
	var c Contents
	if len(data) > maxContentsBytes {
		return c, fmt.Errorf("contents are %d bytes, more than %d", len(data), maxContentsBytes)
	}
	if err := decodeStrict(data, &c); err != nil {
		return Contents{}, fmt.Errorf("contents: %w", err)
	}
	return c, nil
}

func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("data after the value")
	}
	return nil
}

// Check reports the first way the contents break the limits, or nil.
func (c Contents) Check() error {
	if c.Format != Format {
		return fmt.Errorf("contents format %d is not %d", c.Format, Format)
	}
	if !screenPattern.MatchString(c.Screen) {
		return fmt.Errorf("screen name %q is not two ids joined by /", c.Screen)
	}
	for _, key := range slices.Sorted(maps.Keys(c.Words)) {
		if !idPattern.MatchString(key) {
			return fmt.Errorf("word name %q is not an id", key)
		}
		if err := text("word "+key, c.Words[key], maxWord, true); err != nil {
			return err
		}
	}
	if len(c.Steps) == 0 {
		return errors.New("contents have no step")
	}
	if len(c.Steps) > maxSteps {
		return fmt.Errorf("contents have %d steps, more than %d", len(c.Steps), maxSteps)
	}
	seen := map[string]bool{}
	for _, s := range c.Steps {
		if err := id("step", s.ID, seen); err != nil {
			return err
		}
		if err := s.check(); err != nil {
			return fmt.Errorf("step %q: %w", s.ID, err)
		}
		// The drawing quotes a notice's reference under this word and holds
		// no word of its own.
		if len(s.Notices) > 0 && c.Words["reference"] == "" {
			return fmt.Errorf("step %q has notices, so the contents need the word reference", s.ID)
		}
		// Nor does a piece's drawing: it writes the words of its role.
		for _, r := range PieceRoles {
			if *s.pieceAt(r) == nil {
				continue
			}
			for _, w := range PieceWords[r] {
				if c.Words[w] == "" {
					return fmt.Errorf("step %q has %s, so the contents need the word %s", s.ID, r, w)
				}
			}
		}
	}
	return nil
}

func (s Step) check() error {
	if err := text("title", s.Title, maxTitle, true); err != nil {
		return err
	}
	if err := text("lead", s.Lead, maxLead, false); err != nil {
		return err
	}
	if len(s.Notices) > maxNotices {
		return fmt.Errorf("%d notices, more than %d", len(s.Notices), maxNotices)
	}
	if len(s.Fields) > maxFields {
		return fmt.Errorf("%d fields, more than %d", len(s.Fields), maxFields)
	}
	if len(s.Actions) > maxPageActions {
		return fmt.Errorf("%d actions, more than %d", len(s.Actions), maxPageActions)
	}
	if len(s.Facts) > maxFacts {
		return fmt.Errorf("%d facts, more than %d", len(s.Facts), maxFacts)
	}
	seen := map[string]bool{}
	for _, f := range s.Facts {
		if f.Format != "" && f.Format != "code" {
			return fmt.Errorf("unknown format for fact %s", f.ID)
		}
		if err := id("fact", f.ID, seen); err != nil {
			return err
		}
		if err := text("fact "+f.ID+" label", f.Label, maxFactLabel, true); err != nil {
			return err
		}
	}
	seen = map[string]bool{}
	for _, n := range s.Notices {
		if err := id("notice", n.ID, seen); err != nil {
			return err
		}
		if err := oneOf("notice "+n.ID+" tone", n.Tone, tones); err != nil {
			return err
		}
		if err := text("notice "+n.ID, n.Text, maxNotice, true); err != nil {
			return err
		}
	}
	seen = map[string]bool{}
	for _, f := range s.Fields {
		if err := id("field", f.ID, seen); err != nil {
			return err
		}
		if err := text("field "+f.ID+" label", f.Label, maxFieldLabel, true); err != nil {
			return err
		}
		if err := oneOf("field "+f.ID+" kind", f.Kind, kinds); err != nil {
			return err
		}
		if err := text("field "+f.ID+" hint", f.Hint, maxHint, false); err != nil {
			return err
		}
		if f.Validation != "" {
			switch f.Validation {
			case "eightDigits":
				if f.Kind != "code" {
					return fmt.Errorf("validation on field %s requires a code field", f.ID)
				}
			case "document":
				if f.Kind != "multiline" {
					return fmt.Errorf("validation on field %s requires a multiline field", f.ID)
				}
			case "passTime", "versionLabel", "evidenceRef", "settingName", "publicValue", "hostname", "storeId", "search", "packageId", "repoUrl", "repoRef":
				if f.Kind != "text" {
					return fmt.Errorf("validation on field %s requires a text field", f.ID)
				}
			default:
				return fmt.Errorf("unknown validation rule for field %s", f.ID)
			}
		}
		if err := f.checkChoice(); err != nil {
			return err
		}
	}
	// A step's actions and its collection's actions share their ids.
	seen = map[string]bool{}
	primary := 0
	for _, a := range s.Actions {
		if err := a.check(seen); err != nil {
			return err
		}
		if a.Toggle {
			return fmt.Errorf("action %s is a toggle; only a collection's action may be one", a.ID)
		}
		if a.Weight == "primary" {
			primary++
		}
	}
	if s.Submit != "" && (!seen[s.Submit] || len(s.Fields) == 0) {
		return fmt.Errorf("submit must name an action on a step with fields")
	}
	if primary > 1 {
		return errors.New("more than one primary action; a step has at most one primary action")
	}
	if s.Collection != nil {
		if err := s.Collection.check(seen); err != nil {
			return fmt.Errorf("collection %q: %w", s.Collection.ID, err)
		}
	}
	// A piece's id is not a field's or another piece's of the step: a move
	// is reported under it, beside the fields' values.
	taken := map[string]string{}
	for _, f := range s.Fields {
		taken[f.ID] = "field " + f.ID
	}
	for _, r := range PieceRoles {
		p := *s.pieceAt(r)
		if p == nil {
			continue
		}
		if err := p.check(r); err != nil {
			return fmt.Errorf("%s %q: %w", r, p.ID, err)
		}
		if other, ok := taken[p.ID]; ok {
			return fmt.Errorf("%s %q: the id is also %s's; a piece's id is its own in its step", r, p.ID, other)
		}
		taken[p.ID] = "the " + string(r) + " piece"
	}
	return nil
}

// check checks the piece of the role: its id, its label, what it reads with
// no data, and does, which groups needs and no other piece has.
func (p Piece) check(r Role) error {
	if err := id("piece", p.ID, map[string]bool{}); err != nil {
		return err
	}
	if err := text("label", p.Label, maxPieceLabel, true); err != nil {
		return err
	}
	if err := text("empty text", p.Empty, maxEmpty, true); err != nil {
		return err
	}
	switch {
	case r != RoleGroups && p.Does != "":
		return fmt.Errorf("does %q: only groups has does", p.Does)
	case r == RoleGroups && p.Does == "":
		return errors.New("groups has no does: what the flow does when a person is moved")
	case r == RoleGroups && !doesPattern.MatchString(p.Does):
		return fmt.Errorf("does %q is not a name such as movePerson", p.Does)
	}
	return nil
}

// checkChoice checks what only a choice may have: options and does.
func (f Field) checkChoice() error {
	if f.Kind != "choice" {
		if len(f.Options) > 0 || f.Does != "" {
			return fmt.Errorf("field %s has options or does, which only a choice may have", f.ID)
		}
		return nil
	}
	if n := len(f.Options); n != 0 && (n < minOptions || n > maxOptions) {
		return fmt.Errorf("field %s has %d options; a choice has none, or %d to %d", f.ID, n, minOptions, maxOptions)
	}
	seen := map[string]bool{}
	for _, o := range f.Options {
		if err := id("field "+f.ID+" option", o.ID, seen); err != nil {
			return err
		}
		if err := text("field "+f.ID+" option "+o.ID+" label", o.Label, maxOptionLabel, true); err != nil {
			return err
		}
	}
	if f.Does != "" && !doesPattern.MatchString(f.Does) {
		return fmt.Errorf("field %s does %q is not a name such as pickScreen", f.ID, f.Does)
	}
	return nil
}

// check checks the action's id against seen, then its label, weight and does.
func (a Action) check(seen map[string]bool) error {
	if err := id("action", a.ID, seen); err != nil {
		return err
	}
	if err := text("action "+a.ID+" label", a.Label, maxActionLabel, true); err != nil {
		return err
	}
	if err := oneOf("action "+a.ID+" weight", a.Weight, weights); err != nil {
		return err
	}
	if !doesPattern.MatchString(a.Does) {
		return fmt.Errorf("action %s does %q is not a name such as passkeySignIn", a.ID, a.Does)
	}
	return nil
}

// check checks the collection. seen holds the ids of its step's actions.
func (l Collection) check(seen map[string]bool) error {
	if err := id("collection", l.ID, map[string]bool{}); err != nil {
		return err
	}
	if err := text("label", l.Label, maxListLabel, true); err != nil {
		return err
	}
	if err := text("empty text", l.Empty, maxEmpty, true); err != nil {
		return err
	}
	if len(l.Actions) > maxActions {
		return fmt.Errorf("%d actions, more than %d", len(l.Actions), maxActions)
	}
	for _, a := range l.Actions {
		if err := a.check(seen); err != nil {
			return err
		}
		if a.Weight == "primary" {
			return fmt.Errorf("action %s is primary; a collection's action never is", a.ID)
		}
	}
	return nil
}

// id checks an id's form and that it is not yet in seen, then adds it.
func id(what, value string, seen map[string]bool) error {
	if !idPattern.MatchString(value) {
		return fmt.Errorf("%s id %q is not lower case letters, digits and -, at most 40", what, value)
	}
	if seen[value] {
		return fmt.Errorf("%s id %q is used twice", what, value)
	}
	seen[value] = true
	return nil
}

// text checks a length in characters, and that required text is there.
func text(what, value string, limit int, required bool) error {
	if required && value == "" {
		return fmt.Errorf("%s is empty", what)
	}
	if n := utf8.RuneCountInString(value); n > limit {
		return fmt.Errorf("%s is %d characters, longer than %d", what, n, limit)
	}
	return nil
}

func oneOf(what, value string, allowed []string) error {
	if slices.Contains(allowed, value) {
		return nil
	}
	return fmt.Errorf("%s %q is not one of %v", what, value, allowed)
}
