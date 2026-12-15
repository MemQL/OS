// Package pieces holds the data a flow hands each kind of piece a step may
// show (figures, shares, a calendar, links, a process, groups): each kind's
// type and the check its data passes before it is drawn, one file per kind.
// The contents only name a piece and say what it reads with no data; the
// data is neither contents nor arrangement. The package imports only the
// standard library, so any flow can make the data.
//
// Every kind's check uses the shared helpers below instead of its own: isID
// for an id in the contents' form, chars for a length in characters, and
// finite for a number that is neither NaN nor an infinity.
package pieces

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"
)

// checks holds each kind's check of its data, by role: it reads the data with
// decode, then holds it to the kind's own limits. A hand-kept list: each kind
// adds its one line, in the order figures, shares, calendar, links, process,
// groups.
var checks = map[string]func([]byte) error{
	"figures":  checkFigures,
	"shares":   checkShares,
	"calendar": checkCalendar,
	"groups":   checkGroups,
}

// Check checks the data of a piece of the role: strict JSON, then the
// kind's own limits. A role with no check yet refuses any data.
func Check(role string, data []byte) error {
	if err := oneValue(data); err != nil {
		return fmt.Errorf("pieces: %s: %w", role, err)
	}
	check, ok := checks[role]
	if !ok {
		return fmt.Errorf("pieces: %s: no check for this role yet, so no data is taken", role)
	}
	if err := check(data); err != nil {
		return fmt.Errorf("pieces: %s: %w", role, err)
	}
	return nil
}

// oneValue reports why the data is not one JSON value with no object
// holding a key twice. Of a repeated key, encoding/json may merge what both
// hold, where a browser keeps only the last.
func oneValue(data []byte) error {
	if !json.Valid(data) {
		return errors.New("the data is not one JSON value")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := keysOnce(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("the data is not one JSON value")
	}
	return nil
}

// keysOnce reads one value from dec, refusing an object that holds a key
// twice, at any depth.
func keysOnce(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, _ := key.(string)
			if seen[name] {
				return fmt.Errorf("the key %q is twice in one object", name)
			}
			seen[name] = true
			if err := keysOnce(dec); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for dec.More() {
			if err := keysOnce(dec); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = dec.Token() // the closing delimiter
	return err
}

// decode reads data into v, a pointer to a kind's type, strictly: one value
// and nothing after it, no unknown field, and every key of an object read
// into a struct the exact JSON name of one of its fields. encoding/json alone
// takes a key in another case, which a browser reading the same data does
// not. A kind's check calls it first.
func decode(data []byte, v any) error {
	if err := exactKeys(json.NewDecoder(bytes.NewReader(data)), reflect.TypeOf(v)); err != nil {
		return err
	}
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

var unmarshaler = reflect.TypeFor[json.Unmarshaler]()

// exactKeys reads one value from dec as it decodes into t, and refuses a key
// of an object read into a struct that is not the exact name of a field. A
// value of a type that reads itself is not looked into.
func exactKeys(dec *json.Decoder, t reflect.Type) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	open, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch {
	case reflect.PointerTo(t).Implements(unmarshaler):
		return skip(dec)
	case open == '{' && t.Kind() == reflect.Struct:
		fields := jsonFields(t)
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, _ := key.(string)
			field, ok := fields[name]
			if !ok {
				return fmt.Errorf("%q is not a field of %s", name, t.Name())
			}
			if err := exactKeys(dec, field); err != nil {
				return err
			}
		}
	case open == '{' && t.Kind() == reflect.Map:
		for dec.More() {
			if _, err := dec.Token(); err != nil {
				return err
			}
			if err := exactKeys(dec, t.Elem()); err != nil {
				return err
			}
		}
	case open == '[' && (t.Kind() == reflect.Slice || t.Kind() == reflect.Array):
		for dec.More() {
			if err := exactKeys(dec, t.Elem()); err != nil {
				return err
			}
		}
	default:
		// Not what t reads: decoding it reports the mismatch.
		return skip(dec)
	}
	_, err = dec.Token() // the closing delimiter
	return err
}

// skip reads the rest of an object or array whose opening is read.
func skip(dec *json.Decoder) error {
	for depth := 1; depth > 0; {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
	return nil
}

// jsonFields returns the struct's fields by their JSON names, the fields of
// an embedded struct with no name of its own among them.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	fields := map[string]reflect.Type{}
	for i := range t.NumField() {
		f := t.Field(i)
		tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case tag == "-", !f.IsExported() && !f.Anonymous:
			continue
		case f.Anonymous && tag == "" && f.Type.Kind() == reflect.Struct:
			for name, ft := range jsonFields(f.Type) {
				fields[name] = ft
			}
			continue
		case tag == "":
			tag = f.Name
		}
		fields[tag] = f.Type
	}
	return fields
}

// idPattern is the contents' id form, the same one the screen package holds
// as idPattern in interface/screen/contents.go.
var idPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// isID reports whether s is an id in the contents' form: a lower-case letter,
// then up to 39 lower-case letters, digits or hyphens.
func isID(s string) bool { return idPattern.MatchString(s) }

// newID holds an id of a kind of thing to the contents' form, and to once
// among the ids seen in where (the period, the data), and notes it as seen.
func newID(kind, id, where string, seen map[string]bool) error {
	if !isID(id) {
		return fmt.Errorf("the %s id %q is not an id", kind, id)
	}
	if seen[id] {
		return fmt.Errorf("the %s id %s is in the %s twice", kind, id, where)
	}
	seen[id] = true
	return nil
}

// chars holds s to a length of min to max characters (not bytes), and names
// what it is in the error.
func chars(what, s string, min, max int) error {
	if n := utf8.RuneCountInString(s); n < min || n > max {
		return fmt.Errorf("%s is %d characters, want %d to %d", what, n, min, max)
	}
	return nil
}

// finite refuses a number that is NaN or an infinity, and names what it is
// in the error.
func finite(what string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("%s is not a finite number", what)
	}
	return nil
}

// value holds a value, when there is one, to a finite number: a missing
// value (nil) is allowed.
func value(what string, v *float64) error {
	if v == nil {
		return nil
	}
	return finite(what, *v)
}

// amount holds an amount, when there is one, to a finite number of at least
// 0: a missing amount (nil) is allowed.
func amount(what string, v *float64) error {
	if err := value(what, v); err != nil {
		return err
	}
	if v != nil && *v < 0 {
		return errors.New(what + " is negative")
	}
	return nil
}

// firstError returns the first error that is not nil.
func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
