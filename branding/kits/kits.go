// Package kits holds the eight brand kits an instance wears when no account
// has chosen one. It is data only: it imports nothing of Branding.
package kits

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"slices"
)

// Mode is a kit's colours for light or for dark.
type Mode struct {
	Background string   `json:"background"`
	Text       string   `json:"text"`
	Accent     string   `json:"accent"`
	OnAccent   string   `json:"onAccent"`
	AccentText string   `json:"accentText,omitempty"` // a suggested ink in the accent's colour
	Series     []string `json:"series,omitempty"`     // suggested colours for chart series
}

// Kit is one built-in kit.
type Kit struct {
	ID        string `json:"id"`
	Name      string `json:"name"`  // the brand's name
	Label     string `json:"label"` // the scheme's name
	Light     Mode   `json:"light"`
	Dark      Mode   `json:"dark"`
	MarkLight []byte `json:"-"` // the mark as SVG, for a light page
	MarkDark  []byte `json:"-"` // the mark as SVG, for a dark page
}

//go:embed data/*
var files embed.FS

// all is read once at start; a bad file stops the program.
var all = load()

func load() []Kit {
	data, err := files.ReadFile("data/kits.json")
	if err != nil {
		panic(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var list []Kit
	if err := dec.Decode(&list); err != nil {
		panic(fmt.Sprintf("kits: %v", err))
	}
	for i := range list {
		k := &list[i]
		if k.ID == "" {
			panic("kits: a kit has no id")
		}
		if k.MarkLight, err = files.ReadFile("data/" + k.ID + "-light.svg"); err != nil {
			panic(fmt.Sprintf("kit %s: %v", k.ID, err))
		}
		if k.MarkDark, err = files.ReadFile("data/" + k.ID + "-dark.svg"); err != nil {
			panic(fmt.Sprintf("kit %s: %v", k.ID, err))
		}
	}
	return list
}

func (k Kit) clone() Kit {
	k.Light.Series = slices.Clone(k.Light.Series)
	k.Dark.Series = slices.Clone(k.Dark.Series)
	k.MarkLight = slices.Clone(k.MarkLight)
	k.MarkDark = slices.Clone(k.MarkDark)
	return k
}

// Builtin returns the eight kits, Evergreen first, each call a fresh copy.
func Builtin() []Kit {
	out := make([]Kit, len(all))
	for i, k := range all {
		out[i] = k.clone()
	}
	return out
}

// ByID returns the built-in kit with the id.
func ByID(id string) (Kit, bool) {
	for _, k := range all {
		if k.ID == id {
			return k.clone(), true
		}
	}
	return Kit{}, false
}
