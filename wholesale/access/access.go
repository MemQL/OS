// Package access is what the instance and the worker that changes a store's
// customers tell each other, as two files in a private directory that only the
// two share: which checks of buyers' access wait, and what became of each. The
// worker holds the store's credential and reaches no part of the instance, and
// the instance never holds the credential.
package access

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	commerce "github.com/MemQL/OS/commerceapp"
)

const (
	// Tag is the customer tag of a wholesale buyer. The store's own automatic
	// discounts are conditioned on it, and the storefront knows it by this name.
	Tag = "memql-wholesale"

	Grant  = "grant"  // the buyer's customer is to have the tag
	Remove = "remove" // it is to be gone

	// Why a check failed, for a person to put right in the store.
	FaultUnverified = "email_unverified" // the customer never proved the address
	FaultCustomer   = "customer_refused" // the store made no customer for it
	FaultTag        = "tag_refused"      // the store did not take the change
	FaultDenied     = "access_denied"    // the store denies the app: approval or a permission

	// Fresh is how long a list of checks is acted on: past it a decision may have
	// been made that the worker was not told of.
	Fresh = 5 * time.Minute
	// Most is the checks of one list.
	Most = 50

	workFile, doneFile = "work.json", "done.json"
	fileLimit          = 1 << 20
)

// Pin is the one store a worker is for, as the operator configured it on both
// sides.
type Pin struct {
	Account, Store string
	commerce.Binding
}

// Check is one check of a buyer's access that waits. Position is its place in the
// application's decision log, so a result can never be taken for another check's.
type Check struct {
	Position string `json:"position"`
	Change   string `json:"change"`
	Email    string `json:"email"`
	// Customer is the store's customer that was given the tag, when it is known.
	Customer string `json:"customer,omitempty"`
}

// Work is the checks that wait, in the order they are to be done.
type Work struct {
	Pin    string    `json:"pin"`
	At     time.Time `json:"at"`
	Checks []Check   `json:"checks"`
}

// Result is what the worker verified in the store. Fault is empty when the change
// stands there.
type Result struct {
	Position string `json:"position"`
	Change   string `json:"change"`
	Customer string `json:"customer,omitempty"`
	Fault    string `json:"fault,omitempty"`
}

// Done is the results for the checks that still wait.
type Done struct {
	Pin     string   `json:"pin"`
	Results []Result `json:"results"`
}

var (
	bareID   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	customer = regexp.MustCompile(`^gid://shopify/Customer/[0-9]{1,20}$`)

	errPrivate = errors.New("the access directory is not a private one")
)

// Customer reports whether id names a customer of a store.
func Customer(id string) bool { return customer.MatchString(id) }

// Valid reports whether a result is one the worker can come to.
func (r Result) Valid() bool {
	switch r.Fault {
	case "":
		return Customer(r.Customer) || r.Change == Remove && r.Customer == ""
	case FaultUnverified, FaultCustomer, FaultTag, FaultDenied:
		return r.Customer == "" || Customer(r.Customer)
	}
	return false
}

// ParsePin reads ACCOUNT/STORE/SHOP.myshopify.com.
func ParsePin(text string) (Pin, bool) {
	parts := strings.Split(text, "/")
	if len(parts) != 3 {
		return Pin{}, false
	}
	pin := Pin{parts[0], parts[1], commerce.Binding{Domain: parts[2]}}
	return pin, bareID.MatchString(pin.Account) && bareID.MatchString(pin.Store) && pin.ValidDomain()
}

func (p Pin) String() string { return p.Account + "/" + p.Store + "/" + p.Domain }

// Open makes the shared directory when it is not there, and refuses one that
// anybody else may read.
func Open(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return errPrivate
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return errPrivate
	}
	return nil
}

func SaveWork(dir string, w Work) error { return save(dir, workFile, w) }
func SaveDone(dir string, d Done) error { return save(dir, doneFile, d) }

// LoadWork is the list for a pin, or an empty one when there is none that is
// fresh.
func LoadWork(dir string, pin Pin, now time.Time) (Work, error) {
	var w Work
	if err := load(dir, workFile, &w); err != nil {
		return Work{}, err
	}
	if w.Pin != pin.String() || w.At.After(now.Add(time.Minute)) || now.Sub(w.At) > Fresh || len(w.Checks) > Most {
		return Work{}, nil
	}
	return w, nil
}

// LoadDone is the results for a pin, or none.
func LoadDone(dir string, pin Pin) (Done, error) {
	var d Done
	if err := load(dir, doneFile, &d); err != nil || d.Pin != pin.String() {
		return Done{Pin: pin.String()}, err
	}
	return d, nil
}

// save replaces a file whole, so the other side never reads half of one.
func save(dir, name string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > fileLimit {
		return errors.New("the access file is too large")
	}
	f, err := os.CreateTemp(dir, "."+name+"-") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closed := f.Close(); err != nil || closed != nil {
		return errors.Join(err, closed)
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

// load reads a file into v, and leaves v as it is when there is none.
func load(dir, name string, v any) error {
	f, err := os.Open(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, fileLimit+1))
	if err != nil || len(raw) > fileLimit || json.Unmarshal(raw, v) != nil {
		return errors.New("the access file cannot be read")
	}
	return nil
}
