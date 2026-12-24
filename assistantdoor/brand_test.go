package assistantdoor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// branded stands for Branding. It answers one document, and notes which
// account it was asked for and how much had been read by then.
type branded struct {
	doc      string
	err      error
	accounts []string
	before   func() int
	readsBy  []int
}

func (b *branded) CompanyBrand(_ context.Context, account string) ([]byte, error) {
	b.accounts = append(b.accounts, account)
	if b.before != nil {
		b.readsBy = append(b.readsBy, b.before())
	}
	return []byte(b.doc), b.err
}

func (b *branded) IntegrationName() string                     { return "branding" }
func (b *branded) Capabilities() []memql.IntegrationCapability { return nil }

func brandDoor(run *recorded, brand brands) *door {
	d := testDoor(run)
	d.brand = brand
	d.tools = d.brandTools()
	return d
}

func inACatalogue() *recorded { return &recorded{answer: discovery.Answer{Version: 1}} }

// markOf is a mark as Branding writes it, of size bytes.
func markOf(size int) string {
	data := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{'x'}, size))
	return `{"mediaType":"image/png","data":"` + data + `","width":64}`
}

const (
	lightColours = `{"background":"#fff","text":"#000","accent":"#060","onAccent":"#fff","accentText":"#040","series":["#060","#006"]}`
	darkColours  = `{"background":"#000","text":"#fff","accent":"#0a0","onAccent":"#000"}`
)

// The door gives the fields it knows and no other: a field Branding gains
// does not appear by itself.
func TestGetBrand(t *testing.T) {
	run := inACatalogue()
	brand := &branded{doc: `{"kits":[
		{"id":"brandkit-one","name":"Acme","label":"House","added":"later","mark":{"mediaType":"image/svg+xml","data":"PHN2Zy8+","added":1},
		 "light":` + strings.Replace(lightColours, "{", `{"added":"later",`, 1) + `,"dark":` + darkColours + `},
		{"id":"brandkit-two","name":"Other","label":"Second","light":` + darkColours + `,"dark":` + lightColours + `}]}`}
	brand.before = func() int { return len(run.sent) }
	wantAnswer(t, ask(t, brandDoor(run, brand), "get_brand", nil),
		`{"value":{"name":"Acme","light":`+lightColours+`,"dark":`+darkColours+`,"mark":{"mediaType":"image/svg+xml","data":"PHN2Zy8+"}}}`)
	wantSent(t, run, asked{operation: "myApps"})
	if !slices.Equal(brand.accounts, []string{"acme"}) || !slices.Equal(brand.readsBy, []int{1}) {
		t.Errorf("asked for the brand of %q after %v reads", brand.accounts, brand.readsBy)
	}
}

func TestGetBrandIsNotReadForSomeoneRefused(t *testing.T) {
	run := &recorded{err: &app.QueryRefusal{Code: memql.CodeCapabilityNotHeld, Status: http.StatusForbidden, Reference: "ERR-000000000000"}}
	brand := &branded{doc: `{"kits":[]}`}
	got := ask(t, brandDoor(run, brand), "get_brand", nil)
	if !strings.Contains(got, `"not_allowed"`) || len(brand.accounts) != 0 {
		t.Errorf("answered %s, and asked for the brand of %q", got, brand.accounts)
	}
}

func TestGetBrandWithNoKit(t *testing.T) {
	for name, brand := range map[string]brands{"no kit": &branded{doc: `{"kits":[]}`}, "no Branding": nil} {
		got := ask(t, brandDoor(inACatalogue(), brand), "get_brand", nil)
		if got != `{"value":{"name":"Acme"}}` {
			t.Errorf("%s: answered %s", name, got)
		}
	}
}

func TestGetBrandStaysUnderTheLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		dark          int
		kept, leftOut []string
	}{
		"three of the largest":   {64 << 10, []string{"mark"}, []string{"markLight", "markDark"}},
		"a small one after them": {100, []string{"mark", "markDark"}, []string{"markLight"}},
	} {
		t.Run(name, func(t *testing.T) {
			brand := &branded{doc: `{"kits":[{"name":"Acme","light":` + lightColours + `,"dark":` + darkColours +
				`,"mark":` + markOf(64<<10) + `,"markLight":` + markOf(64<<10) + `,"markDark":` + markOf(tc.dark) + `}]}`}
			got := ask(t, brandDoor(inACatalogue(), brand), "get_brand", nil)
			if len(got) >= maxResultBytes {
				t.Fatalf("the text is %d bytes", len(got))
			}
			var answered struct {
				Value map[string]json.RawMessage `json:"value"`
			}
			var leftOut []string
			if json.Unmarshal([]byte(got), &answered) != nil || json.Unmarshal(answered.Value["leftOut"], &leftOut) != nil {
				t.Fatalf("answered %.200s", got)
			}
			var kept []string
			for _, mark := range []string{"mark", "markLight", "markDark"} {
				if answered.Value[mark] != nil {
					kept = append(kept, mark)
				}
			}
			if !slices.Equal(kept, tc.kept) || !slices.Equal(leftOut, tc.leftOut) {
				t.Errorf("kept %q and left out %q", kept, leftOut)
			}
		})
	}
}

// A brand that cannot be read is a failure, never a company without one.
func TestGetBrandThatCannotBeRead(t *testing.T) {
	for name, tc := range map[string]struct {
		brand *branded
		cause string
	}{
		"Branding fails":            {&branded{err: errors.New("no file store")}, "no file store"},
		"a document that is broken": {&branded{doc: `{"kits":`}, "unexpected end of JSON input"},
		// An answer of another shape is not a company without a brand.
		"a document without kits": {&branded{doc: `{}`}, "has no kits"},
		"kits under another name": {&branded{doc: `{"wornKits":[]}`}, "has no kits"},
		"no document":             {&branded{doc: `null`}, "has no kits"},
		"kits that are null":      {&branded{doc: `{"kits":null}`}, "has no kits"},
		"a kit without a name":    {&branded{doc: `{"kits":[{}]}`}, "has no name"},
	} {
		t.Run(name, func(t *testing.T) {
			d := brandDoor(inACatalogue(), tc.brand)
			var log bytes.Buffer
			d.logger = slog.New(slog.NewTextHandler(&log, nil))
			got := ask(t, d, "get_brand", nil)
			id := reference.FindString(got)
			if id == "" || !strings.Contains(got, `"error"`) || strings.Contains(got, tc.cause) {
				t.Errorf("answered %s", got)
			}
			if !strings.Contains(log.String(), tc.cause) || !strings.Contains(log.String(), id) {
				t.Errorf("the log has not the cause under the reference:\n%s", log.String())
			}
		})
	}
}

type otherPlugin struct{}

func (otherPlugin) IntegrationName() string                     { return "branding" }
func (otherPlugin) Capabilities() []memql.IntegrationCapability { return nil }

// The door a node serves has the node's Branding on it, and the door of a node
// without Branding has none.
func TestTheDoorFindsBrandingAmongThePlugIns(t *testing.T) {
	with := func(plugin memql.IntegrationProvider) *fakeWiring {
		return &fakeWiring{path: "/mcp", on: true, plugins: map[string]memql.IntegrationProvider{"branding": plugin}}
	}
	there := &branded{}
	if d, err := newDoor(with(there)); err != nil || d.brand != brands(there) {
		t.Errorf("with Branding: %v", err)
	}
	if d, err := newDoor(&fakeWiring{}); err != nil || d.brand != nil {
		t.Errorf("without Branding: %v", err)
	}
	// A Branding that cannot be asked stops the node, rather than leave every
	// company without its brand.
	broken := with(otherPlugin{})
	if err := mount(broken); err == nil || len(broken.routes) != 0 {
		t.Errorf("with a Branding that gives no brand of a company: error %v, routes %v", err, broken.routes)
	}
}
