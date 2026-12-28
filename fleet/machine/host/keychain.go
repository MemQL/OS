package host

import (
	"cmp"
	"errors"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxSecret = 4096

type keyAction int

const (
	put keyAction = iota + 1
	get
	remove
)

type keyOperation func(keyAction, string, []byte) ([]byte, error)

// Keychain's zero value uses the local login keychain, and stores under
// memql-fleet's name. There is no silent fallback to a file, command-line
// argument or environment variable.
type Keychain struct {
	Service string // the name a program's keys are stored under, as Names has it
	call    keyOperation
}

func (k Keychain) service() string { return cmp.Or(k.Service, Fleet.Keys) }

var errKey = errors.New("Fleet Keychain operation failed")

func validText(s string) bool {
	return s != "" && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (k Keychain) perform(op keyAction, id, key string) (string, error) {
	if !validText(id) || len(id) > 512 || op == put && (!validText(key) || len(key) > maxSecret) {
		return "", errKey
	}
	call := k.call
	if call == nil {
		call = func(op keyAction, id string, data []byte) ([]byte, error) {
			return platformKey(k.service(), op, id, data)
		}
	}
	data := []byte(key)
	defer clear(data)
	out, err := call(op, id, data)
	defer clear(out)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if op == remove {
			return "", nil
		}
		return "", os.ErrNotExist
	case errors.Is(err, os.ErrExist):
		return "", os.ErrExist
	case errors.Is(err, errUnsupported):
		return "", errUnsupported
	case err != nil:
		return "", errKey
	}
	if op != get {
		return "", nil
	}
	if len(out) > maxSecret || !validText(string(out)) {
		return "", errKey
	}
	return string(out), nil
}

// Put adds a new item. An existing entry must be explicitly removed first.
func (k Keychain) Put(id, key string) error      { _, err := k.perform(put, id, key); return err }
func (k Keychain) Get(id string) (string, error) { return k.perform(get, id, "") }
func (k Keychain) Delete(id string) error        { _, err := k.perform(remove, id, ""); return err }
