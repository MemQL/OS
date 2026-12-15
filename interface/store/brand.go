package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/taste"
	"github.com/MemQL/OS/interface/view"
)

// brands is what the store asks Branding: as JSON, the kits people of an
// account may wear, the default first. The interface imports no app, so it
// declares the one method it needs and finds Branding among the node's
// plug-ins.
type brands interface {
	PublicBrand(ctx context.Context, account string) (doc []byte, err error)
}

// brandingPlugin is the plug-in Branding registers.
const brandingPlugin = "branding"

const (
	maxBrandName = 80         // characters a screen shows of a brand's name, and of a kit's label
	defaultName  = "MemQL OS" // the name when the node's setting gives none
	neutralKit   = "neutral"  // the id of the kit worn when Branding cannot be read
	kitsKept     = 10 * time.Second
	failedKept   = 2 * time.Second // how long the neutral answer of a failed read is held
)

// markTypes are the media types a mark may have in a view.
var markTypes = map[string]bool{"image/svg+xml": true, "image/png": true, "image/webp": true}

// fallbackName is the name a screen shows when the account's brand gives
// none: the node's brand name setting, trimmed, when it has 1 to 80
// characters; else "MemQL OS".
func fallbackName(setting string) string {
	name := strings.TrimSpace(setting)
	if n := utf8.RuneCountInString(name); n < 1 || n > maxBrandName {
		return defaultName
	}
	return name
}

// wornKit is one kit people of an account may wear: its id, the brand a
// screen shows and the colours it is worked out from.
type wornKit struct {
	id    string
	brand view.Brand
	kit   look.Kit
}

// publicMark is a mark in Branding's document.
type publicMark struct {
	MediaType string `json:"mediaType"`
	Data      []byte `json:"data"`
}

// publicKit is one kit of Branding's document. Its modes carry the kit's
// suggestions, accentText and series, when it has them.
type publicKit struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Label     string      `json:"label"`
	Light     look.Mode   `json:"light"`
	Dark      look.Mode   `json:"dark"`
	Mark      *publicMark `json:"mark"` // for both modes
	MarkLight *publicMark `json:"markLight"`
	MarkDark  *publicMark `json:"markDark"`
}

// keptKits is an account's list and when it stops being used.
type keptKits struct {
	list    []wornKit
	until   time.Time
	welcome *keptWelcome // the welcome's document made from list; nil for a failed read, whose document is never kept
}

// kitCache keeps each account's list for a while, so a burst of reads costs
// one read of Branding. Its zero value is ready.
type kitCache struct {
	mu   sync.Mutex
	byID map[string]keptKits
}

// brandOf is the brand and the kit of the account's list with the id, else
// the list's first: the account's default.
func (s *service) brandOf(ctx context.Context, account, kitID string) (view.Brand, look.Kit) {
	return pick(s.kitsOf(ctx, account), kitID)
}

// pick is the brand and the kit of the list with the id, else the list's
// first. The list is never empty.
func pick(list []wornKit, kitID string) (view.Brand, look.Kit) {
	for _, k := range list {
		if k.id == kitID {
			return k.brand, k.kit
		}
	}
	return list[0].brand, list[0].kit
}

// kitsOf is the list of kits people of the account may wear, the default
// first. It is never empty: with no Branding, an error, a document that
// cannot be read or no kit that can be worn, it is the neutral kit with the
// node's name. A list read from Branding is kept for ten seconds by the
// service's clock; the neutral answer of a failed read is held for two, so
// a failing Branding is asked at most once in two seconds.
func (s *service) kitsOf(ctx context.Context, account string) []wornKit {
	if s.brands == nil {
		return s.neutral()
	}
	now := s.now()
	s.kits.mu.Lock()
	kept, ok := s.kits.byID[account]
	s.kits.mu.Unlock()
	if ok && now.Before(kept.until) {
		return kept.list
	}
	entry := keptKits{list: s.read(ctx, account), until: now.Add(kitsKept), welcome: &keptWelcome{}}
	if entry.list == nil {
		entry = keptKits{list: s.neutral(), until: now.Add(failedKept)}
	}
	s.kits.mu.Lock()
	defer s.kits.mu.Unlock()
	if s.kits.byID == nil {
		s.kits.byID = map[string]keptKits{}
	}
	for id, k := range s.kits.byID {
		if !now.Before(k.until) {
			delete(s.kits.byID, id)
		}
	}
	s.kits.byID[account] = entry
	return entry.list
}

// read asks Branding for the account's kits; nil when it fails, its
// document cannot be read or it has no kit that can be worn.
func (s *service) read(ctx context.Context, account string) []wornKit {
	doc, err := s.brands.PublicBrand(ctx, account)
	if err != nil {
		return nil
	}
	list := s.wearable(doc)
	if len(list) == 0 {
		return nil
	}
	return list
}

// neutral is the list when Branding cannot be read: the neutral kit with the
// node's name and no mark.
func (s *service) neutral() []wornKit {
	return []wornKit{{id: neutralKit, brand: view.Brand{Name: s.brandName, Kit: neutralKit}, kit: look.Neutral()}}
}

// wearable reads Branding's document. A kit that cannot be read, whose id is
// not a plain id or whose colours fail the check is left out.
func (s *service) wearable(doc []byte) []wornKit {
	var d struct {
		Kits []json.RawMessage `json:"kits"`
	}
	if json.Unmarshal(doc, &d) != nil {
		return nil
	}
	var list []wornKit
	for _, raw := range d.Kits {
		var k publicKit
		if json.Unmarshal(raw, &k) != nil || !taste.PlainID(k.ID) {
			continue
		}
		colours := look.Kit{Light: k.Light, Dark: k.Dark}
		if colours.Check() != nil {
			continue
		}
		b := view.Brand{Name: cut(k.Name), Kit: k.ID, Label: cut(k.Label), Mark: dataOf(k.MarkLight)}
		if b.Name == "" {
			b.Name = s.brandName
		}
		if b.Mark == "" {
			b.Mark = dataOf(k.Mark)
		}
		if dark := dataOf(k.MarkDark); dark != b.Mark {
			b.MarkDark = dark
		}
		list = append(list, wornKit{id: k.ID, brand: b, kit: colours})
	}
	return list
}

// cut trims a text and cuts it to the characters a screen shows.
func cut(s string) string {
	s = strings.TrimSpace(s)
	if runes := []rune(s); len(runes) > maxBrandName {
		s = string(runes[:maxBrandName])
	}
	return s
}

// dataOf is a mark as a data: address, or none when it has a media type a
// view may not carry or no data.
func dataOf(m *publicMark) string {
	if m == nil || !markTypes[m.MediaType] || len(m.Data) == 0 {
		return ""
	}
	return "data:" + m.MediaType + ";base64," + base64.StdEncoding.EncodeToString(m.Data)
}
