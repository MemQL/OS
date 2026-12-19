package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/taste"
	"github.com/MemQL/OS/interface/view"
)

// When home offers picking again: once there are kinds whose layout the
// person was never asked, 7 days after their last picks and 30 after they
// last put it off; else 90 days after both.
const (
	checkInAfterPicks  = 7 * 24 * time.Hour
	checkInAfterSnooze = 30 * 24 * time.Hour
	checkInAnyway      = 90 * 24 * time.Hour
)

// The card home shows.
const (
	cardFirst   = "first"   // never picked and never put off
	cardCheckIn = "checkin" // due again
	cardNone    = "none"
)

// signInKind is the kind of example screen the sign-in is.
const signInKind = "signin"

// defaultMode is the mode of a person who has chosen none: the device's.
const defaultMode = "auto"

// lookValues are the four values of a person's look, in the order they are
// checked.
var lookValues = []string{"look", "kit", "density", "mode"}

// ownLook is the answer of the look's operations: the caller's own look in
// the account as it now stands.
type ownLook struct {
	PreviewRevision string          `json:"previewRevision,omitempty"`
	Has             bool            `json:"has"`
	Look            string          `json:"look"`
	Kit             string          `json:"kit"`
	Density         string          `json:"density"`
	Mode            string          `json:"mode"`
	Effective       lookEffective   `json:"effective"`
	Taste           json.RawMessage `json:"taste"`
	Picks           json.RawMessage `json:"picks"`
	PickedAt        string          `json:"pickedAt"`
	SnoozedAt       string          `json:"snoozedAt"`
	Card            string          `json:"card"`
	Kits            []lookKit       `json:"kits"` // the kits the account offers, the default first
}

// lookKit is one kit the account offers, named as the welcome names it: by
// its label, else by its brand's name.
type lookKit struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// lookEffective is what a person's screens are drawn with.
type lookEffective struct {
	Look      string `json:"look"`
	Kit       string `json:"kit"`
	Density   string `json:"density"`
	Mode      string `json:"mode"`
	SignInWay string `json:"signInWay"`
}

// preference is a person's own look as stored. A value that is not a plain
// id, a taste or picks that no longer pass their checks, and a time that does
// not parse read as empty.
type preference struct {
	look, kit, density, mode string
	taste                    taste.Taste
	tasteJSON, picksJSON     string // the canonical forms saved, or empty
	picks                    []taste.Pick
	pickedAt, snoozedAt      string
	updatedAt                string    // as read, empty with no row: the stamp a write is made over
	version                  time.Time // the newest version of the row as read, zero with no row: what a write is fenced on
}

func (p preference) has() bool {
	return p.look != "" || p.kit != "" || p.density != "" || p.mode != "" || p.tasteJSON != ""
}

// value is one of the four values by name.
func (p *preference) value(key string) *string {
	switch key {
	case "look":
		return &p.look
	case "kit":
		return &p.kit
	case "density":
		return &p.density
	}
	return &p.mode
}

// known is what the instance can name in a taste.
func known() taste.Known {
	return taste.Known{Looks: lookIDs(), Ways: examples.Known()}
}

// ownLook reads or changes the caller's own look in the account.
func (s *service) ownLook(ctx context.Context, op string, args map[string]any) (ownLook, error) {
	account, err := fullAccount(text(args, "accountId"))
	if err != nil {
		return ownLook{}, err
	}
	ctx, failures, c, err := s.enter(ctx, account)
	if err != nil {
		return ownLook{}, err
	}
	// Each change is made to the row as read and written over that row
	// alone. When another write came first, the row is read again and the
	// change made once more; a second loss answers a conflict.
	var p preference
	for attempt := 0; ; attempt++ {
		p, err = s.readPreferenceToWrite(ctx, account, c.user)
		if err == nil {
			err = failures.Err()
		}
		if err != nil {
			return ownLook{}, err
		}
		write := true
		switch op {
		case opLookRead:
			write = false
		case opLookSet:
			write, err = s.setLook(ctx, account, args, &p)
		case opLookSaveWelcome:
			// Check on each fenced retry, including a write racing this one.
			if revision := text(args, "previewRevision"); revision != "" {
				current := s.answerLook(ctx, account, p)
				if !s.canPreview(ctx, account) || revision != current.revision(account, p.updatedAt) {
					return ownLook{}, errLookChanged()
				}
				if err := failures.Err(); err != nil {
					return ownLook{}, err
				}
			}
			err = s.saveWelcome(ctx, account, args, &p)
		case opLookSnooze:
			p.snoozedAt = s.stamp()
		default:
			err = errors.New("interface store: unknown operation " + op)
		}
		if err != nil {
			return ownLook{}, err
		}
		if !write {
			break
		}
		err = s.savePreference(ctx, c, &p)
		if err == nil {
			break
		}
		if !s.lost(ctx, c, p.updatedAt, err) {
			return ownLook{}, err
		}
		if attempt == 1 {
			lookConflicts.Add(1)
			return ownLook{}, errLookChanged()
		}
		lookRetries.Add(1)
	}
	answer := s.answerLook(ctx, account, p)
	if s.canPreview(ctx, account) {
		answer.PreviewRevision = answer.revision(account, p.updatedAt)
	}
	if err := failures.Err(); err != nil {
		return ownLook{}, err
	}
	return answer, nil
}

// offeredKit is the id of the kit in the list named by the text: its id, or,
// for a text with no colon, the part of its id after the last colon, as the
// wire gives a stored kit's id.
func offeredKit(kits []wornKit, named string) (string, bool) {
	for _, k := range kits {
		if named != "" && (k.id == named || !strings.Contains(named, ":") && strings.HasSuffix(k.id, ":"+named)) {
			return k.id, true
		}
	}
	return "", false
}

// checkValue checks one of the four values against its closed list, and
// answers it as it is kept: a kit in the list's form.
func (s *service) checkValue(ctx context.Context, account, key, value string) (string, error) {
	switch key {
	case "look":
		if _, ok := look.ByID(value); !ok {
			return "", invalid("a look of the instance, such as quiet")
		}
	case "kit":
		id, ok := offeredKit(s.kitsOf(ctx, account), value)
		if !ok {
			return "", invalid("the id of a kit the account offers")
		}
		return id, nil
	case "density":
		if !slices.Contains(view.Densities, value) {
			return "", invalid("a room: compact, normal or roomy")
		}
	case "mode":
		if !slices.Contains(view.Modes, value) {
			return "", invalid("a mode: auto, light or dark")
		}
	}
	return value, nil
}

// setLook sets each of the four values given; an empty text clears one.
// It reports whether any was given. Nothing is set unless all pass.
func (s *service) setLook(ctx context.Context, account string, args map[string]any, p *preference) (bool, error) {
	next := *p
	given := false
	for _, key := range lookValues {
		if args[key] == nil {
			continue
		}
		v, isText := args[key].(string)
		if !isText {
			return false, invalid("a text for " + key)
		}
		if v != "" {
			var err error
			if v, err = s.checkValue(ctx, account, key, v); err != nil {
				return false, err
			}
		}
		*next.value(key) = v
		given = true
	}
	*p = next
	return given, nil
}

// saveWelcome takes the result of picking: the four values, each given (an
// empty text is "as the account", as in setLook), the taste and the picks,
// each kept in canonical form, and the time of picking.
func (s *service) saveWelcome(ctx context.Context, account string, args map[string]any, p *preference) error {
	next := *p
	for _, key := range lookValues {
		v, isText := args[key].(string)
		if !isText {
			return invalid("a text for " + key)
		}
		if v != "" {
			var err error
			if v, err = s.checkValue(ctx, account, key, v); err != nil {
				return err
			}
		}
		*next.value(key) = v
	}
	raw, _ := args["taste"].(string)
	t, err := taste.Parse([]byte(raw), known())
	if err != nil {
		return invalid("a taste of the instance's looks, traits and ways: " + err.Error())
	}
	raw, _ = args["picks"].(string)
	picks, err := taste.ParsePicks([]byte(raw))
	if err != nil {
		return invalid("picks in the welcome's form: " + err.Error())
	}
	next.taste, next.tasteJSON = t, string(t.JSON())
	next.picks, next.picksJSON = picks, string(taste.PicksJSON(picks))
	next.pickedAt = s.stamp()
	*p = next
	return nil
}

// readPreference reads the person's own look in the account by its id, as
// the instance. With no row, or a row of another account or person, the
// person has none. On an error, none comes back with it.
func (s *service) readPreference(ctx context.Context, account, user string) (preference, error) {
	if s.reader == nil {
		return preferenceOf(nil, account, user), errors.New("interface store: no reader on this node")
	}
	id := preferenceRowID(account, user)
	row, found, err := s.reader.Get(ctx, preferenceConcept, id)
	if err != nil || !found || row.ID != id {
		return preferenceOf(nil, account, user), err
	}
	return preferenceOf(row.Fields, account, user), nil
}

// readPreferenceToWrite is readPreference for a change: the row and the time
// of its newest version in one read, so the write can be fenced on it.
func (s *service) readPreferenceToWrite(ctx context.Context, account, user string) (preference, error) {
	fields, version, found, err := s.rows.row(ctx, preferenceConcept, preferenceRowID(account, user))
	if err != nil || !found {
		return preferenceOf(nil, account, user), err
	}
	p := preferenceOf(fields, account, user)
	p.version = version
	return p, nil
}

// preferenceOf is the person's look as the stored fields hold it; none for
// no fields, or fields of another account or person.
func preferenceOf(fields map[string]any, account, user string) preference {
	p := preference{taste: taste.Taste{V: 1}}
	if fields == nil || text(fields, "accountId") != account || text(fields, "personId") != user {
		return p
	}
	for _, key := range lookValues {
		if v := text(fields, key); taste.PlainID(v) {
			*p.value(key) = v
		}
	}
	p.updatedAt = text(fields, "updatedAt")
	if t, ok := storedTaste(text(fields, "taste")); ok {
		p.taste, p.tasteJSON = t, string(t.JSON())
	}
	if picks, err := taste.ParsePicks([]byte(text(fields, "picks"))); err == nil {
		p.picks, p.picksJSON = picks, string(taste.PicksJSON(picks))
	}
	for _, at := range []struct {
		key string
		to  *string
	}{{"pickedAt", &p.pickedAt}, {"snoozedAt", &p.snoozedAt}} {
		if v := text(fields, at.key); v != "" {
			if _, err := time.Parse(time.RFC3339, v); err == nil {
				*at.to = v
			}
		}
	}
	return p
}

// storedTaste reads a saved taste, leaving out a look, a trait or a way the
// instance no longer knows and keeping the rest. A taste that fails its
// checks otherwise reads as none.
func storedTaste(raw string) (taste.Taste, bool) {
	if raw == "" {
		return taste.Taste{}, false
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		return taste.Taste{}, false
	}
	ways := examples.Known()
	keep := map[string]func(key string, value json.RawMessage) bool{
		"looks":  func(key string, _ json.RawMessage) bool { return slices.Contains(lookIDs(), key) },
		"traits": func(key string, _ json.RawMessage) bool { return taste.KnownTrait(key) },
		"ways": func(key string, value json.RawMessage) bool {
			var way string
			return json.Unmarshal(value, &way) == nil && slices.Contains(ways[key], way)
		},
	}
	for name, known := range keep {
		var m map[string]json.RawMessage
		if top[name] == nil || json.Unmarshal(top[name], &m) != nil || m == nil {
			continue
		}
		for key, value := range m {
			if !known(key, value) {
				delete(m, key)
			}
		}
		top[name], _ = json.Marshal(m)
	}
	cleaned, err := json.Marshal(top)
	if err != nil {
		return taste.Taste{}, false
	}
	t, err := taste.Parse(cleaned, known())
	return t, err == nil
}

// savePreference writes the person's own look, as the instance, fenced on
// the row it was read from, with a stamp later than that row's.
func (s *service) savePreference(ctx context.Context, c caller, p *preference) error {
	stamp := s.stampAfter(p.updatedAt)
	err := writeOver(ctx, s.rows, savePreference, map[string]any{
		"recordId": preferenceRowID(c.account, c.user), "accountId": c.account, "personId": c.user,
		"look": p.look, "kit": p.kit, "density": p.density, "mode": p.mode,
		"taste": p.tasteJSON, "picks": p.picksJSON, "pickedAt": p.pickedAt, "snoozedAt": p.snoozedAt,
		"updatedAt": stamp,
	}, p.updatedAt, p.version)
	if err == nil {
		p.updatedAt = stamp
	}
	return err
}

// stampAfter is the clock's time, to the nanosecond, made later than the
// stamp before when the clock has not passed it: two writes in one tick
// still get two stamps, each later than the last.
func (s *service) stampAfter(before string) string {
	now := s.now().UTC()
	if t, err := time.Parse(time.RFC3339Nano, before); err == nil && !now.After(t) {
		now = t.Add(time.Nanosecond)
	}
	return now.Format(time.RFC3339Nano)
}

// lost reports whether a write failed because another write of the row came
// first: the engine's fence or the guard said so, or the row's stamp is no
// longer the one read.
//
// It can also say so of a write that was in fact stored, when the write
// committed and its reply was lost: the stamp read again is then the write's
// own. The operation then makes its change once more, or answers the
// conflict after a second such loss, though the change was kept. That is
// harmless: every look operation sets values and adds none, so making a
// change twice leaves what making it once does.
func (s *service) lost(ctx context.Context, c caller, readAt string, err error) bool {
	if memql.IsRowVersionChanged(err) || errors.Is(err, errStale) {
		return true
	}
	now, readErr := s.readPreference(ctx, c.account, c.user)
	return readErr == nil && now.updatedAt != readAt
}

// lookRetries counts the changes to a person's look that lost to another
// write of the row and were made again, in this program. A change that lost
// a second time is not made again: lookConflicts counts it.
var lookRetries atomic.Int64

// lookConflicts counts the changes to a person's look that lost twice and
// answered the conflict instead of being made again, in this program.
var lookConflicts atomic.Int64

// LookRetries is how many changes to a person's look lost to another write
// of the row and were made again, in this program: a test reads it to report
// how often a race was met. A change that lost twice is not in it; see
// LookConflicts.
func LookRetries() int64 { return lookRetries.Load() }

// LookConflicts is how many changes to a person's look lost twice to other
// writes of the row and answered the conflict, in this program.
func LookConflicts() int64 { return lookConflicts.Load() }

// errLookChanged is the answer when a change lost to another write twice:
// a conflict the page can show, to try again.
func errLookChanged() error {
	return memql.NewStructuredError(memql.ErrorCodeValidationFailed, "your look changed in another place at the same moment; try again").
		WithDetails(map[string]any{"reason": "changed"})
}

// answerLook is the person's look as an operation answers it.
func (s *service) answerLook(ctx context.Context, account string, p preference) ownLook {
	st, _ := s.readAppearance(ctx, account)
	kits := s.kitsOf(ctx, account)
	offered := make([]lookKit, len(kits))
	for i, k := range kits {
		offered[i] = lookKit{ID: k.id, Name: k.brand.Label}
		if offered[i].Name == "" {
			offered[i].Name = k.brand.Name
		}
	}
	return ownLook{
		Has: p.has(), Look: p.look, Kit: p.kit, Density: p.density, Mode: p.mode,
		Effective: effectiveOf(st, kits, p), Kits: offered,
		Taste: p.taste.JSON(), Picks: taste.PicksJSON(p.picks),
		PickedAt: p.pickedAt, SnoozedAt: p.snoozedAt,
		Card: cardOf(p, s.now()),
	}
}

// effectiveOf is what the person's screens are drawn with: each value the
// person's where set and still valid, else the account's look and room, the
// first kit offered and the device's mode.
func effectiveOf(st stance, kits []wornKit, p preference) lookEffective {
	e := lookEffective{Look: st.look, Kit: kits[0].id, Density: st.density, Mode: defaultMode, SignInWay: signInWay(p.taste)}
	if _, ok := look.ByID(p.look); ok {
		e.Look = p.look
	}
	if id, ok := offeredKit(kits, p.kit); ok {
		e.Kit = id
	}
	if slices.Contains(view.Densities, p.density) {
		e.Density = p.density
	}
	if slices.Contains(view.Modes, p.mode) {
		e.Mode = p.mode
	}
	return e
}

// signInWay is the sign-in example's way for the taste: the one it names,
// if it is a way of that kind; else the one whose arrangement it scores
// best; else the first.
func signInWay(t taste.Taste) string {
	k, ok := examples.ByID(signInKind)
	if !ok || len(k.Ways) == 0 {
		return ""
	}
	if named := t.Ways[signInKind]; named != "" {
		for _, w := range k.Ways {
			if w.ID == named {
				return named
			}
		}
	}
	candidates := make([]screen.Arrangement, len(k.Ways))
	for i, w := range k.Ways {
		candidates[i] = w.Arrangement
	}
	if best, ok := taste.Best(t, candidates, nil, ""); ok {
		for _, w := range k.Ways {
			if w.Arrangement.ID() == best.ID() {
				return w.ID
			}
		}
	}
	return k.Ways[0].ID
}

// cardOf says whether home should offer picking at the time now.
func cardOf(p preference, now time.Time) string {
	if p.pickedAt == "" && p.snoozedAt == "" {
		return cardFirst
	}
	// since reports whether d has passed since the time at, or at is empty.
	since := func(at string, d time.Duration) bool {
		t, err := time.Parse(time.RFC3339, at)
		return at == "" || err != nil || !now.Before(t.Add(d))
	}
	if unasked(p.picks) && since(p.pickedAt, checkInAfterPicks) && since(p.snoozedAt, checkInAfterSnooze) ||
		since(p.pickedAt, checkInAnyway) && since(p.snoozedAt, checkInAnyway) {
		return cardCheckIn
	}
	return cardNone
}

// unasked reports whether some kind with two ways or more never had its
// layout asked in the picks, chosen or passed.
func unasked(picks []taste.Pick) bool {
	for _, k := range examples.Kinds() {
		if len(k.Ways) < 2 {
			continue
		}
		if !slices.ContainsFunc(picks, func(p taste.Pick) bool { return p.Kind == k.ID && p.Step == "layout" }) {
			return true
		}
	}
	return false
}
