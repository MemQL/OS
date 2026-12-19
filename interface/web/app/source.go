// Package webapp is the page people see on an instance, as the node program
// carries it: its TypeScript and styles, bundled when a node first serves
// them, and its one document.
package webapp

import (
	"embed"
	"io/fs"
	"slices"
)

//go:embed src
var source embed.FS

//go:embed page.html
var page []byte

// Inter is the Latin variable face used by the Classic look. See INTER-LICENSE.txt.
//
//go:embed inter.woff2
var inter []byte

func Inter() []byte { return slices.Clone(inter) }

// Source returns the page's TypeScript and styles: the tree under src/, by
// paths such as src/main.ts.
func Source() fs.FS { return source }

// Page returns the page's one document: it loads /app.css and the module
// /app.js and draws in the element #app. It has no inline script or style.
// Each call returns a copy of its own.
func Page() []byte { return slices.Clone(page) }
