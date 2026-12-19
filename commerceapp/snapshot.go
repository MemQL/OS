package commerce

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

type Store struct {
	Account, ID string
	Binding
}
type snapshot struct {
	Store          Store
	Currency, Zone string
	AsOf, Since    time.Time
	Windows        map[string]Window
}

var idPattern = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
var stale = errors.New("store snapshot overdue")

func (k Store) file(dir string) (string, error) {
	if !filepath.IsAbs(dir) || !idPattern.MatchString(k.Account) || !idPattern.MatchString(k.ID) || !k.ValidDomain() {
		return "", unavailable
	}
	return filepath.Join(dir, k.Account+"."+k.ID+".sales.json"), nil
}

var intervals = []string{"day", "week", "month", "quarter", "twelve-months"}

// Publish atomically replaces one store's aggregate snapshot. No tokens,
// customer records, raw responses or individual events enter the file.
func Publish(dir string, k Store, d Dataset) error {
	path, err := k.file(dir)
	if err != nil {
		return err
	}
	s := snapshot{k, d.Currency, d.Zone, d.AsOf, d.Since, map[string]Window{}}
	for _, period := range intervals {
		w, err := d.Window(period)
		if err != nil {
			return err
		}
		s.Windows[period] = w
	}
	f, err := os.CreateTemp(dir, ".summary-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	encoded, err := json.Marshal(s)
	if err == nil && len(encoded) > 4<<20 {
		err = incomplete
	}
	if err == nil {
		_, err = f.Write(encoded)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return unavailable
	}
	return os.Rename(f.Name(), path)
}
func Read(dir string, k Store, period string, now time.Time) (snapshot, error) {
	var empty, s snapshot
	path, err := k.file(dir)
	if err != nil {
		return empty, err
	}
	f, err := os.Open(path)
	if err != nil {
		return empty, unavailable
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4<<20+1))
	if err != nil || len(raw) > 4<<20 || json.Unmarshal(raw, &s) != nil || s.Store != k || s.Windows[period].Interval != period || period == "" {
		return empty, unavailable
	}
	if s.AsOf.After(now) || now.Sub(s.AsOf) > 30*time.Minute {
		return empty, stale
	}
	return s, nil
}

// Valid checks the destination before the operator supplies a credential.
func (k Store) Valid(dir string) bool { _, e := k.file(dir); return e == nil }
