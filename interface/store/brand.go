package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/view"
)

// brands is what the store asks Branding: as JSON, what an account's chosen
// brand kit shows to anyone. The interface imports no app, so it declares the
// one method it needs and finds Branding among the node's plug-ins.
type brands interface {
	PublicDefault(ctx context.Context, account string) (doc []byte, ok bool, err error)
}

// brandingPlugin is the plug-in Branding registers.
const brandingPlugin = "branding"

const (
	maxBrandName = 80         // characters a screen shows of a brand's name
	defaultName  = "MemQL OS" // the name when the node's setting gives none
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

// publicKit is Branding's document of an account's chosen kit.
type publicKit struct {
	Name  string    `json:"name"`
	Light look.Mode `json:"light"`
	Dark  look.Mode `json:"dark"`
	Mark  *struct {
		MediaType string `json:"mediaType"`
		Data      []byte `json:"data"`
	} `json:"mark"`
}

// brandOf is the account's brand and the kit its colours come from. Nothing
// from Branding is an error here: with no Branding, no choice, an error or
// a document that does not parse, the brand is the fallback name with the
// neutral colours and no mark.
func (s *service) brandOf(ctx context.Context, account string) (view.Brand, look.Kit) {
	brand, kit := view.Brand{Name: s.brandName}, look.Neutral()
	if s.brands == nil {
		return brand, kit
	}
	doc, ok, err := s.brands.PublicDefault(ctx, account)
	if err != nil || !ok {
		return brand, kit
	}
	var k publicKit
	if json.Unmarshal(doc, &k) != nil {
		return brand, kit
	}
	if name := strings.TrimSpace(k.Name); name != "" {
		if runes := []rune(name); len(runes) > maxBrandName {
			name = string(runes[:maxBrandName])
		}
		brand.Name = name
	}
	if chosen := (look.Kit{Light: k.Light, Dark: k.Dark}); chosen.Check() == nil {
		kit = chosen
	}
	if k.Mark != nil && markTypes[k.Mark.MediaType] && len(k.Mark.Data) > 0 {
		brand.Mark = "data:" + k.Mark.MediaType + ";base64," + base64.StdEncoding.EncodeToString(k.Mark.Data)
	}
	return brand, kit
}
