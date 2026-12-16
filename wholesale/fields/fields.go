// Package fields holds the fields a store declares for its wholesale
// application beyond the application's own: their shape, the rules they keep
// and the form they are stored and printed in.
//
// It stands apart from the app so that os-deploy, which reaches the instance
// through the public SDK alone, can read and check a declaration without
// linking the server: it imports the Engine's DSL parser and the standard
// library, and nothing else. So the rules the shopper surface holds every
// declared field to (deployables/shopper, registry.go: validateField and
// CheckExtraFields) are repeated here, each beside a note naming its twin, and
// the root's TestTheDeclaredFieldsKeepTheShopperSurfacesRules holds the two to
// one another. The app checks a declaration with both.
package fields

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"

	"github.com/MemQL/Engine/component/language/parser"
)

// Field is one field a store declares. A numeric field's value reaches the
// row as a whole number from Minimum to Maximum; every other value is text.
// A sealed field's value is kept as ciphertext only.
type Field struct {
	Name      string   `json:"name"`
	Required  bool     `json:"required,omitempty"`
	MaxLength int      `json:"maxLength,omitempty"`
	Enum      []string `json:"enum,omitempty"`
	Numeric   bool     `json:"numeric,omitempty"`
	Minimum   *int     `json:"minimum,omitempty"`
	Maximum   *int     `json:"maximum,omitempty"`
	Format    string   `json:"format,omitempty"`
	Sealed    bool     `json:"sealed,omitempty"`
}

// Max is the most fields a store declares.
const Max = 32

// Pack is the application's own fields: the form's, which no declared field
// may take. The app declares its form from them.
var Pack = []Field{
	{Name: "companyName", Required: true, MaxLength: 200},
	{Name: "applicantName", Required: true, MaxLength: 120},
	{Name: "applicantEmail", Required: true, MaxLength: 320, Format: formatEmail},
}

// maxLength is the longest bound a field names, in bytes, and the bound of a
// field that names none. Twin: shopper.DefaultMaxLength.
const maxLength = 4096

// The formats a field may name. Twins: shopper.FormatEmail and
// shopper.FormatSHA256.
const (
	formatEmail  = "email"
	formatSHA256 = "sha256"
)

// travelsIn is the argument every declared value reaches the app in. Twin:
// shopper.ExtraArg.
const travelsIn = "details"

// stamped are the names the shopper surface stamps into a post, so a request
// never supplies them. Twin: the keys of shopper's reserved (registry.go).
var stamped = []string{
	"storeId", "siteId", "accountId", "sandbox", "ownerUserId", "id", "concept", "createdAt", "createdBy",
	"submittedAt", "submissionId", "clientAddress", "userAgent",
	"actor", "now", "partition", "config", "trace",
}

// namePattern is a declared field's name: a lower-case letter, then at most
// 63 letters and digits. It is narrower than the shopper surface's fieldName
// (registry.go), which also admits a capital or '_' first and '_' after.
var namePattern = regexp.MustCompile(`^[a-z][A-Za-z0-9]{0,63}$`)

// largest is the largest whole number a declaration holds: the largest a
// decoded JSON number holds exactly.
const largest = 1 << 53

// Parse reads a declaration from the form it arrives in: a list of objects,
// as decoded JSON holds it or as the DSL's parser hands a builtin its
// argument. An object has only the nine keys of a Field, each of its type,
// and its numbers are whole. Nil is no declaration. Parse reads the shape
// only; Check holds what it read to the rules. A refusal names the field,
// by its position when it has no name.
func Parse(raw any) ([]Field, error) {
	var items []map[string]any
	switch list := raw.(type) {
	case nil:
		return nil, nil
	case []map[string]any:
		items = list
	case []any:
		items = make([]map[string]any, len(list))
		for i, v := range list {
			item, ok := v.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("the field at position %d is not an object of a declaration's keys", i+1)
			}
			items[i] = item
		}
	default:
		return nil, errors.New("the declared fields are not a list of field declarations")
	}
	decl := make([]Field, 0, len(items))
	for i, item := range items {
		f, err := parseField(i+1, item)
		if err != nil {
			return nil, err
		}
		decl = append(decl, f)
	}
	return decl, nil
}

// parseField reads one declared field, at position in its list.
func parseField(position int, item map[string]any) (Field, error) {
	name, _ := item["name"].(string)
	if name == "" {
		return Field{}, fmt.Errorf("the field at position %d has no name", position)
	}
	f := Field{Name: name}
	for _, key := range slices.Sorted(maps.Keys(item)) {
		value := item[key]
		var says string
		switch key {
		case "name":
		case "required", "numeric", "sealed":
			b, ok := value.(bool)
			if !ok {
				says = "true or false"
			}
			switch key {
			case "required":
				f.Required = b
			case "numeric":
				f.Numeric = b
			default:
				f.Sealed = b
			}
		case "maxLength", "minimum", "maximum":
			n, ok := Whole(value)
			if !ok {
				says = "a whole number"
			}
			switch key {
			case "maxLength":
				f.MaxLength = n
			case "minimum":
				f.Minimum = &n
			default:
				f.Maximum = &n
			}
		case "format":
			s, ok := value.(string)
			if !ok {
				says = "text"
			}
			f.Format = s
		case "enum":
			members, ok := texts(value)
			if !ok {
				says = "a list of text values"
			}
			f.Enum = members
		default:
			return Field{}, fmt.Errorf("the field %q has the key %q; a declaration's keys are name, required, "+
				"maxLength, enum, numeric, minimum, maximum, format and sealed", name, key)
		}
		if says != "" {
			return Field{}, fmt.Errorf("the field %q: %s is %s", name, key, says)
		}
	}
	return f, nil
}

// Whole is v as a whole number, in any form a number arrives in: an int from
// Go, an int64 from the DSL's parser, a float64 or a json.Number from decoded
// JSON. A number with a fraction, or beyond what decoded JSON holds exactly,
// is not one.
func Whole(v any) (int, bool) {
	var n int64
	switch t := v.(type) {
	case int:
		n = int64(t)
	case int64:
		n = t
	case float64:
		if t != math.Trunc(t) || math.Abs(t) > largest {
			return 0, false
		}
		n = int64(t)
	case json.Number:
		i, err := t.Int64()
		if err != nil {
			return 0, false
		}
		n = i
	default:
		return 0, false
	}
	if n > largest || n < -largest {
		return 0, false
	}
	return int(n), true
}

// texts is v as a list of text values, never nil when v is a list.
func texts(v any) ([]string, bool) {
	switch list := v.(type) {
	case []string:
		return append(make([]string, 0, len(list)), list...), true
	case []any:
		out := make([]string, len(list))
		for i, e := range list {
			s, ok := e.(string)
			if !ok {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	}
	return nil, false
}

// Check holds a declaration to the rules, and names the field that breaks
// one. At most Max fields. A name is a lower-case letter and at most 63
// letters and digits, is no word of the DSL, and is never a field of the
// application's own, a name the shopper surface stamps or the argument the
// values travel in, and is declared once. A maxLength is 0 to 4096 bytes (0:
// the surface's 4096). A format is email or sha256, and is a rule of its own:
// never on a numeric field or an enum. A field is numeric or an enum, not
// both; an enum names at least one value. A numeric field has both bounds,
// and only a numeric field has any; its minimum is not above its maximum. A
// numeric field is never sealed.
func Check(decl []Field) error {
	if len(decl) > Max {
		return fmt.Errorf("a store declares at most %d fields, and the field %q is one more", Max, decl[Max].Name)
	}
	seen := make(map[string]bool, len(decl))
	for _, f := range decl {
		if err := checkField(f, seen); err != nil {
			return err
		}
	}
	return nil
}

// checkField holds one field to the rules; seen holds the names declared
// before it, and gains its own.
func checkField(f Field, seen map[string]bool) error {
	name := f.Name
	switch {
	case !namePattern.MatchString(name):
		return fmt.Errorf("the field %q is not a field name: a lower-case letter, then at most 63 letters and digits", name)
	case !oneIdentifier(name):
		// Twin: isFieldName's lexer half (registry.go).
		return fmt.Errorf("the field %q is a word of the DSL, which no call takes as an argument's name", name)
	case slices.ContainsFunc(Pack, func(own Field) bool { return own.Name == name }):
		// Twin: CheckExtraFields' "is one of form.Fields".
		return fmt.Errorf("the field %q is one of the application's own fields", name)
	case slices.Contains(stamped, name):
		// Twin: validateField's reserved.
		return fmt.Errorf("the field %q is stamped server-side, and a post never supplies it", name)
	case name == travelsIn:
		// Twin: CheckExtraFields' ExtraArg.
		return fmt.Errorf("the field %q is the argument every declared value travels in", name)
	case seen[name]:
		// Twin: validateField's seen.
		return fmt.Errorf("the field %q is declared twice", name)
	}
	seen[name] = true
	switch {
	case f.MaxLength < 0 || f.MaxLength > maxLength:
		// Twin, for the negative half: validateField's MaxLength < 0.
		return fmt.Errorf("the field %q has a maxLength of %d; a maxLength is 0 to %d bytes, and 0 is %d",
			name, f.MaxLength, maxLength, maxLength)
	case f.Format != "" && f.Format != formatEmail && f.Format != formatSHA256:
		// Twin: validateField's known formats.
		return fmt.Errorf("the field %q has the format %q; the formats are %q and %q", name, f.Format, formatEmail, formatSHA256)
	case f.Format != "" && (f.Numeric || f.Enum != nil):
		// Twin: validateField's "a format is a rule of its own".
		return fmt.Errorf("the field %q has a format and is numeric or an enum; a format is a rule of its own", name)
	case f.Numeric && f.Enum != nil:
		// Twin: validateField's "both Numeric and an Enum".
		return fmt.Errorf("the field %q is both numeric and an enum", name)
	case f.Enum != nil && len(f.Enum) == 0:
		return fmt.Errorf("the field %q has an empty enum, which no value is in", name)
	case f.Numeric && (f.Minimum == nil || f.Maximum == nil):
		return fmt.Errorf("the field %q is numeric, so it has both a minimum and a maximum", name)
	case !f.Numeric && (f.Minimum != nil || f.Maximum != nil):
		// Twin: validateField's "Bounded but not Numeric".
		return fmt.Errorf("the field %q has a minimum or a maximum, which only a numeric field has", name)
	case f.Numeric && *f.Minimum > *f.Maximum:
		// Twin: validateField's "Minimum above its Maximum".
		return fmt.Errorf("the field %q has a minimum of %d above its maximum of %d", name, *f.Minimum, *f.Maximum)
	case f.Sealed && f.Numeric:
		return fmt.Errorf("the field %q is sealed and numeric; only text is sealed", name)
	}
	return nil
}

// oneIdentifier reports whether the Engine's lexer reads name as one
// identifier token and nothing after it, which keeps out a keyword of the DSL
// (in, not, nil, where and the rest). Twin: the lexer half of the shopper
// surface's isFieldName (registry.go).
func oneIdentifier(name string) bool {
	tokens, err := parser.NewLexer(name).Tokenize()
	return err == nil && len(tokens) == 2 && tokens[0].Type == parser.TokenIdentifier &&
		tokens[0].Literal == name && tokens[1].Type == parser.TokenEOF
}

// Values is a declaration in the form it is stored and printed in: one object
// per field, holding only the keys the field sets. Never nil, so an empty
// declaration is stored as an empty list.
func Values(decl []Field) []map[string]any {
	out := make([]map[string]any, 0, len(decl))
	for _, f := range decl {
		v := map[string]any{"name": f.Name}
		if f.Required {
			v["required"] = true
		}
		if f.MaxLength != 0 {
			v["maxLength"] = f.MaxLength
		}
		if len(f.Enum) > 0 {
			v["enum"] = slices.Clone(f.Enum)
		}
		if f.Numeric {
			v["numeric"] = true
		}
		if f.Minimum != nil {
			v["minimum"] = *f.Minimum
		}
		if f.Maximum != nil {
			v["maximum"] = *f.Maximum
		}
		if f.Format != "" {
			v["format"] = f.Format
		}
		if f.Sealed {
			v["sealed"] = true
		}
		out = append(out, v)
	}
	return out
}
