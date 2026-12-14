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
)

var (
	idPattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	screenPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}/[a-z][a-z0-9-]{0,39}$`)
	doesPattern   = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,39}$`)

	tones   = []string{"info", "problem", "success"}
	kinds   = []string{"text", "email", "code"}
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
	ID      string   `json:"id"`
	Busy    bool     `json:"busy,omitempty"`
	Title   string   `json:"title"`
	Lead    string   `json:"lead,omitempty"`
	Notices []Notice `json:"notices,omitempty"`
	Fields  []Field  `json:"fields,omitempty"`
	Actions []Action `json:"actions,omitempty"`
}

// Notice is a message a step may show. Tone is info, problem or success.
type Notice struct {
	ID   string `json:"id"`
	Tone string `json:"tone"`
	Text string `json:"text"`
}

// Field is a text box. Kind is text, email or code.
type Field struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	Required bool   `json:"required"`
	Autofill string `json:"autofill,omitempty"`
	Hint     string `json:"hint,omitempty"`
}

// Action is a button. Weight is primary, secondary or quiet; Does names what
// the flow does when it is pressed.
type Action struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Weight string `json:"weight"`
	Does   string `json:"does"`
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
	seen := map[string]bool{}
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
	}
	seen = map[string]bool{}
	primary := 0
	for _, a := range s.Actions {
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
		if a.Weight == "primary" {
			primary++
		}
	}
	if primary > 1 {
		return errors.New("more than one primary action; a step has at most one primary action")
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
