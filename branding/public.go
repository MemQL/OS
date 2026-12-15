package branding

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/MemQL/Engine/app"
)

// maxMarkBytes bounds the mark a public view carries inside itself.
const maxMarkBytes = 64 << 10

// markKinds are the kinds a mark may be, in the order they are preferred. A
// wordmark is never one: it already spells the name the view shows.
var markKinds = []string{"symbol", "icon", "logo"}

var markFormats = map[string]bool{"svg": true, "png": true, "webp": true}

// reader reads rows as the instance itself, with no session: one by id, or
// those whose field holds a value.
type reader interface {
	Get(ctx context.Context, concept, id string) (app.Row, bool, error)
	Find(ctx context.Context, concept, field, value string) ([]app.Row, error)
}

var noReader = errors.New("brand kits cannot be read on this node: Branding has no reader")

type publicModes struct {
	Background string `json:"background"`
	Text       string `json:"text"`
	Accent     string `json:"accent"`
	OnAccent   string `json:"onAccent"`
}

type publicMark struct {
	MediaType string `json:"mediaType"`
	Data      []byte `json:"data"` // standard base64, as encoding/json writes bytes
}

type publicKit struct {
	Name  string      `json:"name"`
	Light publicModes `json:"light"`
	Dark  publicModes `json:"dark"`
	Mark  *publicMark `json:"mark,omitempty"`
}

func modesOf(colors map[string]any) publicModes {
	return publicModes{Background: text(colors, "background"), Text: text(colors, "text"), Accent: text(colors, "accent"), OnAccent: text(colors, "onAccent")}
}

// PublicDefault returns, as JSON, what the account's chosen brand kit shows to
// anyone: its name, its colours for light and for dark, and one mark. ok is
// false when the account has chosen no kit, or its kit cannot be shown. It
// checks no caller: the caller decides who may ask.
func (s *service) PublicDefault(ctx context.Context, account string) (doc []byte, ok bool, err error) {
	account, err = accountID(account)
	if err != nil {
		return nil, false, err
	}
	if s.reader == nil {
		return nil, false, noReader
	}
	choiceID := defaultID(account)
	choice, found, err := s.reader.Get(ctx, defaultConcept, choiceID)
	if err != nil || !found || choice.ID != choiceID || text(choice.Fields, "accountId") != account {
		return nil, false, err
	}
	id, err := kitID(text(choice.Fields, "kitId"))
	if err != nil {
		return nil, false, errors.New("invalid brand selection")
	}
	row, found, err := s.reader.Get(ctx, kitConcept, id)
	if err != nil || !found || row.ID != id || text(row.Fields, "status") != "active" || text(row.Fields, "accountId") != account {
		return nil, false, err
	}
	c := catalog{ctx: ctx, files: s.files, starter: kit{AccountID: account}}
	k, err := c.decode(row.Fields, id)
	if err != nil {
		return nil, false, err
	}
	out := publicKit{Name: k.Name, Light: modesOf(k.Light), Dark: modesOf(k.Dark), Mark: c.mark(k, "any")}
	doc, err = json.Marshal(out)
	if err != nil {
		return nil, false, err
	}
	return doc, true, nil
}

// mark is the kit's mark for a mode, any for both: its asset of that mode of
// the first kind it has whose file is small enough and is as its record says.
// With no file store there is none.
func (c *catalog) mark(k kit, mode string) *publicMark {
	if c.files == nil {
		return nil
	}
	for _, kind := range markKinds {
		for _, a := range k.Assets {
			if a.Kind != kind || a.Mode != mode || !markFormats[a.Format] || a.Size > maxMarkBytes {
				continue
			}
			data, err := c.original(a)
			if err != nil {
				continue
			}
			return &publicMark{MediaType: a.MediaType, Data: data}
		}
	}
	return nil
}
