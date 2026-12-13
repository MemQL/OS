package branding

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

// What design tools write for a logo must pass, measured by its view box,
// or by its width and height when it has none.
func TestSafeSVGIsMeasured(t *testing.T) {
	for _, tc := range []struct {
		name          string
		doc           string
		width, height float64
	}{
		{"plain", string(svgDoc("0 0 120 40", `<path d="M0 0h10v10z" fill="#123456"/>`)), 120, 40},
		{"declaration, comment and byte order mark",
			"\ufeff<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- drawn by hand -->\n<svg " + svgNS + " viewBox=\"0,0,24.5,24.5\"><circle cx=\"12\" cy=\"12\" r=\"10\"/></svg>\n", 24.5, 24.5},
		{"size without a view box", `<svg ` + svgNS + ` width="64px" height="32"><rect width="64" height="32"/></svg>`, 64, 32},
		{"internal styles, gradients and references", `<svg ` + svgNS + ` xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 100 100">` +
			`<defs><style>.st0{fill:url(#g)} .st1{fill:#1F6F4A;font-family:'Example Sans'}</style>` +
			`<linearGradient id="g"><stop offset="0" stop-color="#fff"/><stop offset="1" stop-color="#000"/></linearGradient>` +
			`<symbol id="mark"><path d="M0 0h1v1z"/></symbol>` +
			`<filter id="f"><feGaussianBlur stdDeviation="2"/><feOffset dx="1" dy="1"/></filter></defs>` +
			`<use href="#mark"/><use xlink:href="#mark" filter="url(#f)"/>` +
			`<rect class="st0" style="fill: url( '#g' )" width="10" height="10"/>` +
			`<text class="st1" x="0" y="90">Example<tspan>Mark</tspan></text></svg>`, 100, 100},
		{"style in a character data section", string(svgDoc("0 0 10 10", `<style><![CDATA[ .a { fill: #000 } ]]></style><path class="a" d="M0 0h1v1z"/>`)), 10, 10},
		{"editor metadata", `<svg ` + svgNS + ` xmlns:inkscape="http://www.inkscape.org/namespaces/inkscape"` +
			` xmlns:sodipodi="http://sodipodi.sourceforge.net/DTD/sodipodi-0.dtd" xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"` +
			` xmlns:cc="http://creativecommons.org/ns#" xmlns:dc="http://purl.org/dc/elements/1.1/" viewBox="0 0 48 48" sodipodi:docname="mark.svg">` +
			`<title>Mark</title><desc>A test mark</desc>` +
			`<metadata><rdf:RDF><cc:Work rdf:about=""><dc:format>image/svg+xml</dc:format></cc:Work></rdf:RDF></metadata>` +
			`<sodipodi:namedview pagecolor="#ffffff"/><g inkscape:label="Layer 1" inkscape:groupmode="layer"><path d="M0 0h1v1z"/></g></svg>`, 48, 48},
		{"a few reuses", string(svgDoc("0 0 10 10", `<defs><path id="p" d="M0 0h1v1z"/></defs>`+strings.Repeat(`<use href="#p"/>`, 50))), 10, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, h, err := inspectSVG([]byte(tc.doc))
			if err != nil || w != tc.width || h != tc.height {
				t.Fatalf("got %v x %v, %v; want %v x %v", w, h, err, tc.width, tc.height)
			}
		})
	}
}

// Each document breaks one rule. Served as a page or inlined into one, any of
// them could run script, load something from elsewhere, or stall a renderer.
func TestUnsafeSVGIsRefused(t *testing.T) {
	wrap := func(body string) string {
		return `<svg ` + svgNS + ` xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 10 10">` + body + `</svg>`
	}
	bomb := `<path id="l0" d="M0 0h1v1z"/>`
	for i := 1; i <= 8; i++ {
		bomb += fmt.Sprintf(`<g id="l%d">%s</g>`, i, strings.Repeat(fmt.Sprintf(`<use href="#l%d"/>`, i-1), 10))
	}
	for _, tc := range []struct{ name, doc string }{
		{"script", wrap(`<script>alert(1)</script>`)},
		{"script in metadata", wrap(`<metadata><script>alert(1)</script></metadata>`)},
		{"event handler", `<svg ` + svgNS + ` viewBox="0 0 10 10" onload="alert(1)"/>`},
		{"upper-case event handler", wrap(`<path ONCLICK="alert(1)" d="M0 0"/>`)},
		{"namespaced event handler", wrap(`<path xmlns:e="urn:example" e:onload="alert(1)" d="M0 0"/>`)},
		{"link", wrap(`<a href="#x"><path d="M0 0"/></a>`)},
		{"script address", wrap(`<use xlink:href="javascript:alert(1)"/>`)},
		{"reference with a leading space", wrap(`<use href=" #a"/>`)},
		{"reference to another file", wrap(`<use href="other.svg#a"/>`)},
		{"remote image", wrap(`<image href="https://example.test/a.png" width="1" height="1"/>`)},
		{"embedded image", wrap(`<image href="data:image/png;base64,iVBORw0KGgo=" width="1" height="1"/>`)},
		{"filter image", wrap(`<filter id="f"><feImage href="#a"/></filter>`)},
		{"foreign object", wrap(`<foreignObject width="1" height="1"><div xmlns="http://www.w3.org/1999/xhtml">x</div></foreignObject>`)},
		{"page markup", wrap(`<h:script xmlns:h="http://www.w3.org/1999/xhtml">alert(1)</h:script>`)},
		{"default namespace switched to page markup", wrap(`<g xmlns="http://www.w3.org/1999/xhtml"><iframe src="https://example.test/"/></g>`)},
		{"undeclared prefix", wrap(`<x:thing/>`)},
		{"inclusion", wrap(`<xi:include xmlns:xi="http://www.w3.org/2001/XInclude" href="#a"/>`)},
		{"animation", wrap(`<animate attributeName="href" to="javascript:alert(1)"/>`)},
		{"set", wrap(`<set attributeName="fill" to="red"/>`)},
		{"document type", `<!DOCTYPE svg [<!ENTITY a "aaaaaaaa">]><svg ` + svgNS + ` viewBox="0 0 10 10"><text>&a;</text></svg>`},
		{"style sheet instruction", `<?xml-stylesheet href="https://example.test/a.css"?><svg ` + svgNS + ` viewBox="0 0 10 10"/>`},
		{"imported style", wrap(`<style>@import url(https://example.test/a.css);</style>`)},
		{"imported style without url", wrap(`<style>@import "https://example.test/a.css";</style>`)},
		{"remote paint in a style sheet", wrap(`<style>.a{fill:url(https://example.test/p)}</style>`)},
		{"remote paint in a style attribute", wrap(`<path style="fill:url('https://example.test/p')" d="M0 0"/>`)},
		{"remote paint attribute", wrap(`<path fill="URL(https://example.test/p)" d="M0 0"/>`)},
		{"escaped style", wrap(`<style>.a{fill:\75rl(https://example.test/p)}</style>`)},
		{"image set", wrap(`<style>svg{background-image:image-set("https://example.test/a.png" 1x)}</style>`)},
		{"style expression", wrap(`<style>.a{width:expression(alert(1))}</style>`)},
		{"script scheme in a value", wrap(`<path class="javascript:alert(1)" d="M0 0"/>`)},
		{"base address", wrap(`<g xml:base="https://example.test/"><path d="M0 0"/></g>`)},
		{"unknown element", wrap(`<iframe/>`)},
		{"no namespace", `<svg viewBox="0 0 10 10"/>`},
		{"not an image", `<html xmlns="http://www.w3.org/1999/xhtml"/>`},
		{"two documents", wrap(``) + wrap(``)},
		{"malformed", wrap(`<path>`)},
		{"other encoding", `<?xml version="1.0" encoding="ISO-8859-1"?><svg ` + svgNS + ` viewBox="0 0 10 10"/>`},
		{"no size", `<svg ` + svgNS + `><path d="M0 0"/></svg>`},
		{"relative size", `<svg ` + svgNS + ` width="100%" height="100%"/>`},
		{"empty view box", `<svg ` + svgNS + ` viewBox="0 0 0 10"/>`},
		{"negative view box", `<svg ` + svgNS + ` viewBox="0 0 -10 10"/>`},
		{"text before the root", `x` + wrap(``)},
		{"deep nesting", wrap(strings.Repeat("<g>", 300) + strings.Repeat("</g>", 300))},
		{"reference cycle", wrap(`<g id="a"><use href="#b"/></g><g id="b"><use href="#a"/></g>`)},
		{"reference bomb", wrap(bomb)},
		{"over two mebibytes", wrap(`<desc>` + strings.Repeat("a", 2<<20) + `</desc>`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := inspectSVG([]byte(tc.doc)); !errors.Is(err, memql.ErrInvalidArgument) {
				t.Fatalf("accepted or wrongly refused: %v", err)
			}
		})
	}
}
