package branding

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	builtin "github.com/MemQL/OS/branding/kits"
)

// primaryAccount is the instance's own account: the Engine names it "self".
const primaryAccount = accountPrefix + "self"

// maxWornKits bounds the kits an account offers: its default and eleven more.
const maxWornKits = 12

// wornKit is one kit people may wear, as anyone may see it. A built-in kit
// suggests an accent ink and series colours; a stored kit suggests none.
type wornKit struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`  // the brand's name
	Label     string       `json:"label"` // the kit's own name
	Light     builtin.Mode `json:"light"`
	Dark      builtin.Mode `json:"dark"`
	Mark      *publicMark  `json:"mark,omitempty"` // for both modes
	MarkLight *publicMark  `json:"markLight,omitempty"`
	MarkDark  *publicMark  `json:"markDark,omitempty"`
}

// PublicBrand returns, as JSON, the kits people of the account may wear, the
// default first. It is never empty. It checks no caller: the caller decides
// who may ask.
//
// They are the account's own kits (CompanyBrand) or, when it has chosen none,
// for any other account the primary account's, by the same rule; and when that
// chose none either, the eight built-in kits, Evergreen first.
func (s *service) PublicBrand(ctx context.Context, account string) (doc []byte, err error) {
	list, err := s.ownKits(ctx, account)
	if err == nil && len(list) == 0 {
		if id, _ := accountID(account); id != primaryAccount {
			list, err = s.ownKits(ctx, primaryAccount)
		}
	}
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		list = builtinKits()
	}
	return brandDocument(list)
}

// CompanyBrand returns, as PublicBrand does, the kits of the account's own
// choosing, and neither another account's nor a built-in one: its list is
// empty when the account chose no default that can be shown. It checks no
// caller either.
func (s *service) CompanyBrand(ctx context.Context, account string) (doc []byte, err error) {
	list, err := s.ownKits(ctx, account)
	if err != nil {
		return nil, err
	}
	return brandDocument(list)
}

// ownKits are the kits the account itself offers, none on a node that reads no
// rows.
func (s *service) ownKits(ctx context.Context, account string) ([]wornKit, error) {
	account, err := accountID(account)
	if err != nil || s.reader == nil {
		return nil, err
	}
	return s.offered(ctx, account)
}

// brandDocument writes a list of kits, and an empty one as a list.
func brandDocument(list []wornKit) ([]byte, error) {
	if list == nil {
		list = []wornKit{}
	}
	return json.Marshal(struct {
		Kits []wornKit `json:"kits"`
	}{list})
}

// offered is the account's chosen kit, then its other active offered kits by
// name without regard to case, then name, then id, at most twelve in all.
// The operations keep at most twelve kits of an account offered, so the read
// that finds them stays small. It is empty when the account has chosen no kit
// that can be shown. Only a failed read is an error.
func (s *service) offered(ctx context.Context, account string) ([]wornKit, error) {
	choiceID := defaultID(account)
	choice, found, err := s.reader.Get(ctx, defaultConcept, choiceID)
	if err != nil || !found || choice.ID != choiceID || text(choice.Fields, "accountId") != account {
		return nil, err
	}
	id, err := kitID(text(choice.Fields, "kitId"))
	if err != nil {
		return nil, nil
	}
	row, found, err := s.reader.Get(ctx, kitConcept, id)
	if err != nil || !found || row.ID != id {
		return nil, err
	}
	c := catalog{ctx: ctx, files: s.files, starter: kit{AccountID: account}}
	chosen, ok := c.wearable(row.Fields, id)
	if !ok {
		return nil, nil
	}
	rows, err := s.reader.Find(ctx, kitConcept, "offeredTo", account)
	if err != nil {
		return nil, err
	}
	var others []kit
	for _, r := range rows {
		other, err := kitID(r.ID)
		if err != nil || other == id || r.Fields["offered"] != true || text(r.Fields, "offeredTo") != account {
			continue
		}
		if k, ok := c.wearable(r.Fields, other); ok {
			others = append(others, k)
		}
	}
	slices.SortFunc(others, func(a, b kit) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	if len(others) > maxWornKits-1 {
		others = others[:maxWornKits-1]
	}
	list := []wornKit{c.worn(chosen, chosen.Name)}
	for _, k := range others {
		list = append(list, c.worn(k, chosen.Name))
	}
	return list, nil
}

// wearable decodes an active kit of the catalog's account. One that cannot be
// decoded is left out.
func (c *catalog) wearable(row map[string]any, id string) (kit, bool) {
	if text(row, "status") != "active" || text(row, "accountId") != c.starter.AccountID {
		return kit{}, false
	}
	k, err := c.decode(row, id)
	return k, err == nil
}

// worn is a stored kit as people wear it, under the brand's name. Its label
// is its own name.
func (c *catalog) worn(k kit, brand string) wornKit {
	mode := func(colors map[string]any) builtin.Mode {
		return builtin.Mode{Background: text(colors, "background"), Text: text(colors, "text"), Accent: text(colors, "accent"), OnAccent: text(colors, "onAccent")}
	}
	return wornKit{
		ID: k.ID, Name: brand, Label: k.Name, Light: mode(k.Light), Dark: mode(k.Dark),
		Mark: c.mark(k, "any"), MarkLight: c.mark(k, "light"), MarkDark: c.mark(k, "dark"),
	}
}

// builtinKits are the eight built-in kits, each with its mark for light and
// for dark.
func builtinKits() []wornKit {
	var out []wornKit
	for _, k := range builtin.Builtin() {
		out = append(out, wornKit{
			ID: k.ID, Name: k.Name, Label: k.Label, Light: k.Light, Dark: k.Dark,
			MarkLight: &publicMark{MediaType: "image/svg+xml", Data: k.MarkLight},
			MarkDark:  &publicMark{MediaType: "image/svg+xml", Data: k.MarkDark},
		})
	}
	return out
}
