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
	maxSteps         = 12
	maxNotices       = 8
	maxFields        = 6
	maxActions       = 4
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
	maxEmpty         = 240
	minOptions       = 2
	maxOptions       = 8
	maxOptionLabel   = 40
)

var (
	idPattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	screenPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}/[a-z][a-z0-9-]{0,39}$`)
	doesPattern   = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,39}$`)

	tones   = []string{"info", "problem", "success"}
	kinds   = []string{"text", "email", "code", "choice"}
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

// Step is one state of a screen.
type Step struct {
	ID         string      `json:"id"`
	Busy       bool        `json:"busy,omitempty"`
	Title      string      `json:"title"`
	Lead       string      `json:"lead,omitempty"`
	Facts      []Fact      `json:"facts,omitempty"` // at most 8
	Notices    []Notice    `json:"notices,omitempty"`
	Fields     []Field     `json:"fields,omitempty"`
	Actions    []Action    `json:"actions,omitempty"`
	Collection *Collection `json:"collection,omitempty"`
}

// Fact is a labelled value. The flow supplies the value.
type Fact struct {
	ID    string `json:"id"`
	Label string `json:"label"` // at most 60 characters
}

// Collection is a list of items. The flow supplies the items; the contents
// name the list, say what an empty one reads, and give each item's actions.
type Collection struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`             // at most 80 characters
	Empty   string   `json:"empty"`             // at most 240 characters
	Actions []Action `json:"actions,omitempty"` // at most 4, none primary
}

// Notice is a message a step may show. Tone is info, problem or success.
type Notice struct {
	ID   string `json:"id"`
	Tone string `json:"tone"`
	Text string `json:"text"`
}

// Field is a text box, or a pick among options. Kind is text, email, code or
// choice; only a choice has options or does.
type Field struct {
	ID       string        `json:"id"`
	Label    string        `json:"label"`
	Kind     string        `json:"kind"`
	Required bool          `json:"required"`
	Autofill string        `json:"autofill,omitempty"`
	Hint     string        `json:"hint,omitempty"`
	Options  []FieldOption `json:"options,omitempty"` // none, or 2 to 8; with none the flow supplies them
	Does     string        `json:"does,omitempty"`    // what the flow does when the pick changes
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
	if len(s.Actions) > maxActions {
		return fmt.Errorf("%d actions, more than %d", len(s.Actions), maxActions)
	}
	if len(s.Facts) > maxFacts {
		return fmt.Errorf("%d facts, more than %d", len(s.Facts), maxFacts)
	}
	seen := map[string]bool{}
	for _, f := range s.Facts {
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
	if primary > 1 {
		return errors.New("more than one primary action; a step has at most one primary action")
	}
	if s.Collection != nil {
		if err := s.Collection.check(seen); err != nil {
			return fmt.Errorf("collection %q: %w", s.Collection.ID, err)
		}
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
