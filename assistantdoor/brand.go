package assistantdoor

// brand.go: the company's name, colours and mark, for the pages an assistant
// builds. The company is the account the connection works in. The door asks
// Branding for what anyone may see of the kit that account chose, and only
// after the person's own catalogue has answered, so that someone who is no
// longer in the account is refused here as everywhere.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/interface/response"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// brands is what the door asks Branding: as JSON, the kits an account chose for
// itself, the default first, and an empty list when it chose none. The door is
// not built from Branding, so it declares the one method it needs and finds
// Branding among the node's plug-ins.
type brands interface {
	CompanyBrand(ctx context.Context, account string) ([]byte, error)
}

// brandingPlugin is the name Branding registers under.
const brandingPlugin = "branding"

// brandingOf is Branding as this node has it, and nil on a node without it.
func brandingOf(w wiring) (brands, error) {
	plugin := w.Plugin(brandingPlugin)
	if plugin == nil {
		return nil, nil
	}
	brand, ok := plugin.(brands)
	if !ok {
		return nil, errors.New("assistant-door: the Branding plug-in gives no brand of a company")
	}
	return brand, nil
}

// brandColours are the colours of a brand for one mode. These types hold what
// the door answers and nothing else of Branding's document.
type brandColours struct {
	Background string   `json:"background"`
	Text       string   `json:"text"`
	Accent     string   `json:"accent"`
	OnAccent   string   `json:"onAccent"`
	AccentText string   `json:"accentText,omitempty"`
	Series     []string `json:"series,omitempty"`
}

// brandMark is a file somebody uploaded, handed on as data. The door does not
// say that it is safe to put into a page as markup.
type brandMark struct {
	MediaType string `json:"mediaType"`
	Data      []byte `json:"data"`
}

// brandKit is a kit as Branding writes it, and the answer's own shape: a
// company with no kit has its name alone.
type brandKit struct {
	Name      string        `json:"name"`
	Light     *brandColours `json:"light,omitempty"`
	Dark      *brandColours `json:"dark,omitempty"`
	Mark      *brandMark    `json:"mark,omitempty"`
	MarkLight *brandMark    `json:"markLight,omitempty"`
	MarkDark  *brandMark    `json:"markDark,omitempty"`
}

type brandAnswer struct {
	brandKit
	// LeftOut names the marks there was no room for.
	LeftOut []string `json:"leftOut,omitempty"`
}

// brandTools is get_brand.
func (d *door) brandTools() []tool {
	return []tool{
		newTool(mcp.Tool{
			Name: "get_brand", Title: "Get the company's brand", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			Description: "Returns the name, colours and mark of the person's company, for pages you build. A mark is {mediaType, data}: data is the file in standard base64, and mediaType is image/svg+xml, image/png or image/webp. It is an uploaded file: put it into an <img> as a data: address, never into the page as markup.",
		}, d.getBrand),
	}
}

func (d *door) getBrand(ctx context.Context, r *http.Request, who app.Assistant, _ struct{}) (any, error) {
	if _, err := d.myApps(r); err != nil {
		return nil, catalogueFailure(ctx, err)
	}
	// The account is the one the connection works in.
	kit, found, err := d.kit(ctx, who.Account)
	if err != nil {
		response.Logger(ctx).ErrorContext(ctx, "the door for assistants could not read the brand", "cause", err)
		return nil, err
	}
	if !found {
		return brandAnswer{brandKit: brandKit{Name: who.AccountName}}, nil
	}
	return fitted(kit), nil
}

// kit is the first of the account's kits, when the instance has Branding and the
// account chose one. An answer of Branding's that is not as expected is a
// failure, never a company without a brand.
func (d *door) kit(ctx context.Context, account string) (brandKit, bool, error) {
	var none brandKit
	if d.brand == nil {
		return none, false, nil
	}
	doc, err := d.brand.CompanyBrand(ctx, account)
	if err != nil {
		return none, false, fmt.Errorf("asking Branding: %w", err)
	}
	var read struct {
		// A pointer tells an empty list from none.
		Kits *[]brandKit `json:"kits"`
	}
	if err := json.Unmarshal(doc, &read); err != nil {
		return none, false, fmt.Errorf("reading Branding's answer: %w", err)
	}
	switch {
	case read.Kits == nil:
		return none, false, errors.New("Branding's answer has no kits")
	case len(*read.Kits) == 0:
		return none, false, nil
	case (*read.Kits)[0].Name == "":
		return none, false, errors.New("Branding's first kit has no name")
	}
	return (*read.Kits)[0], true, nil
}

// fitted is the answer for a kit, with each of its marks, in order, that the
// answer has room for.
func fitted(kit brandKit) brandAnswer {
	out := brandAnswer{brandKit: kit}
	out.Mark, out.MarkLight, out.MarkDark = nil, nil, nil
	marks := []struct {
		name string
		mark *brandMark
		to   **brandMark
	}{
		{"mark", kit.Mark, &out.Mark},
		{"markLight", kit.MarkLight, &out.MarkLight},
		{"markDark", kit.MarkDark, &out.MarkDark},
	}
	for _, m := range marks {
		if m.mark == nil {
			continue
		}
		*m.to = m.mark
		if !hasRoom(out) {
			*m.to = nil
			out.LeftOut = append(out.LeftOut, m.name)
		}
	}
	return out
}

// hasRoom says whether the answer stays under maxResultBytes, with room left
// to name every mark as left out.
func hasRoom(out brandAnswer) bool {
	out.LeftOut = []string{"mark", "markLight", "markDark"}
	// It holds only text and bytes, so it cannot fail to encode.
	data, _ := json.Marshal(out)
	return len(`{"value":}`)+len(data) < maxResultBytes
}
