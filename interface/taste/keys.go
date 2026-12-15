package taste

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// form is what a JSON value must be, read token by token before it is
// decoded. encoding/json matches field names in any case and lets a repeated
// key win silently; a browser does neither, so both are refused here.
type form struct {
	kind   formKind
	fields map[string]*form // of an object: each field, by its exact name
	elem   *form            // of a map or an array: each value
}

type formKind int

const (
	anyForm    formKind = iota // any value, its objects without repeated keys
	numberForm                 // a number
	stringForm                 // a string
	objectForm                 // an object with exactly the named fields, or null
	mapForm                    // an object of any keys, each once, or null
	arrayForm                  // an array, or null
)

var (
	scoresForm = &form{kind: mapForm, elem: &form{kind: numberForm}}
	tasteForm  = &form{kind: objectForm, fields: map[string]*form{
		"v":      {kind: numberForm},
		"looks":  scoresForm,
		"traits": scoresForm,
		"ways":   {kind: mapForm, elem: &form{kind: stringForm}},
	}}
	picksForm = &form{kind: arrayForm, elem: &form{kind: objectForm, fields: map[string]*form{
		"kind":   {kind: stringForm},
		"step":   {kind: stringForm},
		"shown":  {kind: arrayForm, elem: &form{kind: stringForm}},
		"chosen": {kind: anyForm},
	}}}
)

// checkForm reads the whole of raw and reports the first way it breaks f.
func checkForm(raw []byte, f *form) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := f.check(dec, ""); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("data after the value")
	}
	return nil
}

// check reads one value from dec. at names where it is, for errors.
func (f *form) check(dec *json.Decoder, at string) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); ok && (delim == ']' || delim == '}') {
		return fmt.Errorf("unexpected %v", delim)
	}
	switch f.kind {
	case numberForm:
		if _, ok := tok.(json.Number); !ok {
			return fmt.Errorf("%s is not a number", where(at))
		}
		return nil
	case stringForm:
		if _, ok := tok.(string); !ok {
			return fmt.Errorf("%s is not a string", where(at))
		}
		return nil
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		if f.kind == anyForm || tok == nil {
			return nil
		}
		return fmt.Errorf("%s is not %s", where(at), f.kind.what())
	}
	switch {
	case delim == '{' && (f.kind == anyForm || f.kind == objectForm || f.kind == mapForm):
		return f.checkObject(dec, at)
	case delim == '[' && (f.kind == anyForm || f.kind == arrayForm):
		for i := 0; dec.More(); i++ {
			if err := f.child().check(dec, fmt.Sprintf("%s[%d]", at, i)); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	}
	return fmt.Errorf("%s is not %s", where(at), f.kind.what())
}

// checkObject reads the keys and values of an object whose '{' is read.
func (f *form) checkObject(dec *json.Decoder, at string) error {
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		if seen[key] {
			return fmt.Errorf("key %q repeated in %s", key, where(at))
		}
		seen[key] = true
		child := f.child()
		if f.kind == objectForm {
			if child = f.fields[key]; child == nil {
				return fmt.Errorf("key %q is an unknown field of %s", key, where(at))
			}
		}
		if err := child.check(dec, at+"."+key); err != nil {
			return err
		}
	}
	_, err := dec.Token()
	return err
}

// child is the form of a value inside f's map or array.
func (f *form) child() *form {
	if f.elem == nil {
		return &form{kind: anyForm}
	}
	return f.elem
}

func (k formKind) what() string {
	switch k {
	case objectForm, mapForm:
		return "an object"
	case arrayForm:
		return "an array"
	}
	return "a value"
}

func where(at string) string {
	if at == "" {
		return "the top level"
	}
	return strings.TrimPrefix(at, ".")
}
