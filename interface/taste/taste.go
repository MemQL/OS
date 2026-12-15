// Package taste is what a person's picks among example screens add up to,
// the check of its form, and the score it gives an arrangement. The taste is
// worked out in the browser; the instance only checks it and scores with it.
package taste

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"

	"github.com/MemQL/OS/interface/screen"
)

// The limits of a taste.
const (
	maxBytes  = 8192
	maxLooks  = 64
	maxTraits = 128
	maxWays   = 64
	maxScore  = 50
)

// Taste is what a person's picks add up to.
type Taste struct {
	V      int                `json:"v"`      // 1
	Looks  map[string]float64 `json:"looks"`  // a score by look id
	Traits map[string]float64 `json:"traits"` // a score by trait
	Ways   map[string]string  `json:"ways"`   // the way picked, by kind of screen
}

// Known is what an instance can name: its looks, and the ways of each kind of
// example screen.
type Known struct {
	Looks []string
	Ways  map[string][]string // kind id -> way ids
}

// Parse reads a taste and checks its form against what the instance knows.
func Parse(raw []byte, k Known) (Taste, error) {
	if len(raw) > maxBytes {
		return Taste{}, fmt.Errorf("taste: %d bytes, more than %d", len(raw), maxBytes)
	}
	var t Taste
	if err := decodeStrict(raw, '{', "an object", tasteForm, &t); err != nil {
		return Taste{}, fmt.Errorf("taste: %w", err)
	}
	if t.V != 1 {
		return Taste{}, fmt.Errorf("taste: v %d is not 1", t.V)
	}
	if t.Looks == nil {
		t.Looks = map[string]float64{}
	}
	if t.Traits == nil {
		t.Traits = map[string]float64{}
	}
	if t.Ways == nil {
		t.Ways = map[string]string{}
	}
	if len(t.Looks) > maxLooks {
		return Taste{}, fmt.Errorf("taste: %d looks, more than %d", len(t.Looks), maxLooks)
	}
	if len(t.Traits) > maxTraits {
		return Taste{}, fmt.Errorf("taste: %d traits, more than %d", len(t.Traits), maxTraits)
	}
	if len(t.Ways) > maxWays {
		return Taste{}, fmt.Errorf("taste: %d ways, more than %d", len(t.Ways), maxWays)
	}
	for _, look := range slices.Sorted(maps.Keys(t.Looks)) {
		if !slices.Contains(k.Looks, look) {
			return Taste{}, fmt.Errorf("taste: look %q is not known", look)
		}
		if err := score("look "+look, t.Looks[look]); err != nil {
			return Taste{}, err
		}
	}
	for _, trait := range slices.Sorted(maps.Keys(t.Traits)) {
		if !KnownTrait(trait) {
			return Taste{}, fmt.Errorf("taste: trait %q is not known", trait)
		}
		if err := score("trait "+trait, t.Traits[trait]); err != nil {
			return Taste{}, err
		}
	}
	for _, kind := range slices.Sorted(maps.Keys(t.Ways)) {
		ways, ok := k.Ways[kind]
		if !ok {
			return Taste{}, fmt.Errorf("taste: kind %q is not known", kind)
		}
		if !slices.Contains(ways, t.Ways[kind]) {
			return Taste{}, fmt.Errorf("taste: way %q is not a way of kind %q", t.Ways[kind], kind)
		}
	}
	return t, nil
}

// score checks one score of a taste.
func score(what string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < -maxScore || v > maxScore {
		return fmt.Errorf("taste: %s scores %v, not between -%d and %d", what, v, maxScore, maxScore)
	}
	return nil
}

// decodeStrict reads one JSON value that opens with the given byte and keeps
// to the form f, refusing unknown fields and data after it.
func decodeStrict(raw []byte, opens byte, what string, f *form, v any) error {
	if trimmed := bytes.TrimLeft(raw, " \t\r\n"); len(trimmed) == 0 || trimmed[0] != opens {
		return fmt.Errorf("not %s", what)
	}
	if err := checkForm(raw, f); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("data after the value")
	}
	return nil
}

// JSON is the taste in the form the instance saves: its maps are never
// null. It panics on a score that is not finite, which Parse never returns.
func (t Taste) JSON() []byte {
	for _, m := range []*map[string]float64{&t.Looks, &t.Traits} {
		if *m == nil {
			*m = map[string]float64{}
		}
	}
	if t.Ways == nil {
		t.Ways = map[string]string{}
	}
	data, err := json.Marshal(t)
	if err != nil {
		panic(err)
	}
	return data
}

// Empty reports whether the taste says nothing about layout: no trait and no
// way.
func (t Taste) Empty() bool {
	return len(t.Traits) == 0 && len(t.Ways) == 0
}

// Score is the sum of the taste's scores for the traits the arrangement has.
func Score(t Taste, a screen.Arrangement) float64 {
	var sum float64
	for _, trait := range Traits(a) {
		sum += t.Traits[trait]
	}
	return sum
}

// Best returns the candidate with the highest score, leaving out those whose
// id is in avoid. Among equals it returns the one whose id is prefer, if it is
// among them, else the one listed first. ok is false when there is no
// candidate left.
func Best(t Taste, candidates []screen.Arrangement, avoid map[string]bool, prefer string) (best screen.Arrangement, ok bool) {
	var bestScore float64
	bestIsPreferred := false
	for _, a := range candidates {
		id := a.ID()
		if avoid[id] {
			continue
		}
		s := Score(t, a)
		preferred := id == prefer
		if !ok || s > bestScore || (s == bestScore && preferred && !bestIsPreferred) {
			best, bestScore, bestIsPreferred, ok = a, s, preferred, true
		}
	}
	return best, ok
}
