package branding

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/MemQL/OS/branding/render"
)

// outputsVersion names the recipes below. With the renderer's Version it is
// part of every output's key, so a change to either makes outputs anew.
const outputsVersion = "1"

// recipe is one file every kit's outputs hold.
type recipe struct {
	name   string
	layout string
	w, h   int
	frames []string // a container's frames
	alpha  bool     // an alpha channel even when opaque
}

var recipes = func() []recipe {
	var out []recipe
	add := func(name, layout string, w, h int, frames ...string) {
		out = append(out, recipe{name: name, layout: layout, w: w, h: h, frames: frames})
	}
	squares := func(prefix, layout string, sizes ...int) []string {
		var names []string
		for _, n := range sizes {
			name := fmt.Sprintf("%s-%d.png", prefix, n)
			add(name, layout, n, n)
			names = append(names, name)
		}
		return names
	}
	add("web/favicon.ico", "ico", 48, 48, squares("web/favicon", "plain", 16, 32, 48)...)
	add("web/favicon.svg", "svg", 0, 0)
	add("web/touch-icon-180.png", "opaque", 180, 180)
	squares("web/pwa", "plain", 192, 512)
	squares("web/pwa-maskable", "maskable", 192, 512)
	add("ios/icon-1024.png", "opaque", 1024, 1024)
	add("ios/icon-1024-dark.png", "dark", 1024, 1024)
	add("ios/icon-1024-tinted.png", "tinted", 1024, 1024)
	add("android/adaptive-background.png", "adaptive-background", 432, 432)
	add("android/adaptive-foreground.png", "adaptive-foreground", 432, 432)
	add("android/adaptive-monochrome.png", "monochrome", 432, 432)
	squares("android/legacy", "plain", 48, 72, 96, 144, 192)
	add("android/play-icon-512.png", "opaque", 512, 512)
	out[len(out)-1].alpha = true // Android's app store takes a 32-bit PNG
	add("android/play-feature-1024x500.png", "feature", 1024, 500)
	add("windows/app.ico", "ico", 256, 256, squares("windows/icon", "plain", 16, 24, 32, 48, 64, 128, 256)...)
	add("macos/app.icns", "icns", 1024, 1024, squares("macos/icon", "macos", 16, 32, 64, 128, 256, 512, 1024)...)
	squares("linux/icon", "plain", 16, 24, 32, 48, 64, 128, 256, 512)
	add("linux/icon.svg", "svg", 0, 0)
	return out
}()

var recipeNamed = func() map[string]recipe {
	out := make(map[string]recipe, len(recipes))
	for _, r := range recipes {
		out[r.name] = r
	}
	return out
}()

var mediaTypes = map[string]string{".png": "image/png", ".ico": "image/x-icon", ".icns": "image/icns", ".svg": "image/svg+xml"}

// output is one file of a kit's outputs, or why it could not be made. Its key
// digests everything it is made from: equal keys make equal files.
type output struct {
	MediaType     string
	Width, Height int
	Key, SHA256   string
	Size          int64
	Missing       string
}

// answer is the output as a list or a read shows it.
func (o output) answer() map[string]any {
	if o.Missing != "" {
		return map[string]any{"missing": o.Missing}
	}
	f := map[string]any{"mediaType": o.MediaType, "sha256": o.SHA256, "size": o.Size}
	if o.Width > 0 {
		f["width"], f["height"] = o.Width, o.Height
	}
	return f
}

func outputsField(outputs map[string]output) map[string]any {
	out := make(map[string]any, len(outputs))
	for name, o := range outputs {
		f := o.answer()
		f["key"] = o.Key
		out[name] = f
	}
	return out
}

var (
	corruptOutputs = errors.New("invalid stored brand outputs")
	outputName     = regexp.MustCompile(`^[a-z]+/[a-z0-9-]+\.(png|ico|icns|svg)$`)
)

// decodeOutputs reads the outputs a stored kit holds. A kit stored before it
// had outputs holds none, and its outputs are made when read. Outputs made by
// other recipes than today's keep their names.
func decodeOutputs(raw any) (map[string]output, error) {
	if raw == nil {
		return nil, nil
	}
	stored, ok := raw.(map[string]any)
	if !ok {
		return nil, corruptOutputs
	}
	out := make(map[string]output, len(stored))
	for name, value := range stored {
		f, _ := value.(map[string]any)
		size, _ := number(f["size"])
		w, _ := number(f["width"])
		h, _ := number(f["height"])
		o := output{Key: text(f, "key"), Missing: text(f, "missing")}
		if o.Missing == "" {
			o.MediaType, o.Width, o.Height, o.SHA256, o.Size = text(f, "mediaType"), int(w), int(h), text(f, "sha256"), int64(size)
		}
		made := digest(o.SHA256) && o.Size > 0 && o.Width >= 0 && o.Width <= 1024 && o.Height >= 0 && o.Height <= 1024 && o.MediaType == mediaTypes[path.Ext(name)]
		if !outputName.MatchString(name) || !digest(o.Key) || o.Missing == "" && !made || o.Missing != "" && f["sha256"] != nil {
			return nil, corruptOutputs
		}
		out[name] = o
	}
	return out, nil
}

// outputKey is where an account keeps an output: by the account and by
// content, like its originals.
func outputKey(account, sha string) string {
	return accountDir(account) + "outputs/" + sha
}

// spec is everything one output is made from, and nothing else: its digest is
// the output's key.
type spec struct {
	Version string   `json:"v"`
	Layout  string   `json:"layout"`
	W       int      `json:"w,omitempty"`
	H       int      `json:"h,omitempty"`
	Alpha   bool     `json:"alpha,omitempty"`
	Art     *source  `json:"art,omitempty"`
	Figure  *source  `json:"figure,omitempty"`
	Back    string   `json:"back,omitempty"`
	Frames  []string `json:"frames,omitempty"`
}

func (s spec) key() string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// source is what an output draws: an original, or a monogram of the kit's
// first letter.
type source struct {
	SHA256   string `json:"sha256,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Format   string `json:"format,omitempty"`
	Dark     bool   `json:"dark,omitempty"` // an SVG in its dark color scheme
	Monogram bool   `json:"monogram,omitempty"`
	Letter   string `json:"letter,omitempty"`
	Fill     string `json:"fill,omitempty"` // the monogram's square, if it shows
	Ink      string `json:"ink,omitempty"`  // the monogram's letter, if it shows
}

func (s source) id() string {
	b, _ := json.Marshal(s)
	return string(b)
}

// pick finds the asset of a kind that serves mode: one made for it, else one
// for any mode, else one for the other mode.
func (k kit) pick(kind, mode string) (asset, bool) {
	other := map[string]string{"light": "dark", "dark": "light"}[mode]
	ids := slices.Sorted(maps.Keys(k.Assets))
	for _, m := range []string{mode, "any", other} {
		for _, id := range ids {
			if a := k.Assets[id]; a.Kind == kind && a.Mode == m {
				return a, true
			}
		}
	}
	return asset{}, false
}

// drawn is an original as an output draws it in a mode.
func drawn(a asset, mode string) source {
	return source{SHA256: a.SHA256, Size: a.Size, Format: a.Format, Dark: mode == "dark" && a.Format == "svg"}
}

// icon is the kit's icon in a mode: its own, or else its monogram.
func (k kit) icon(mode string) source {
	if a, ok := k.pick("icon", mode); ok {
		return drawn(a, mode)
	}
	colors := k.Light
	if mode == "dark" {
		colors = k.Dark
	}
	return source{Monogram: true, Letter: monogramLetter(k.Name), Fill: modeColor(colors, "accent"), Ink: modeColor(colors, "onAccent")}
}

func modeColor(colors map[string]any, key string) string {
	return strings.ToUpper(text(colors, key))
}

// monogramLetter is the first letter or digit of a name that the monogram's
// typeface draws, in upper case, or nothing.
func monogramLetter(name string) string {
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			continue
		}
		if u := unicode.ToUpper(r); hasGlyph(u) {
			return string(u)
		}
	}
	return ""
}

func hasGlyph(r rune) bool {
	_, _, ok := render.Glyph(r)
	return ok
}

// plan is what each of the kit's outputs is made from.
func (k kit) plan() map[string]spec {
	version := render.Version + "/" + outputsVersion
	light, dark, back := k.icon("light"), k.icon("dark"), modeColor(k.Light, "background")
	// A monogram's square covers the background, and its layers show one
	// part each: the square, or the letter.
	behind, square, letter := back, light, light
	if light.Monogram {
		behind = ""
		square.Letter, square.Ink, letter.Fill = "", "", ""
	}
	alone := dark
	if dark.Monogram {
		alone.Fill, alone.Ink = "", modeColor(k.Dark, "accent")
	}
	figure := letter
	if symbol, ok := k.pick("symbol", "light"); ok {
		figure = drawn(symbol, "light")
	} else if light.Monogram {
		figure.Ink = "#FFFFFF"
	}
	overrides := k.overrides()
	specs := make(map[string]spec, len(recipes))
	for _, r := range recipes {
		s := spec{Version: version, Layout: r.layout, W: r.w, H: r.h, Alpha: r.alpha}
		if a, ok := overrides[r.name]; ok {
			s.Layout, s.Art = "override", &source{SHA256: a.SHA256, Size: a.Size, Format: a.Format}
			specs[r.name] = s
			continue
		}
		switch r.layout {
		case "plain":
			s.Art = &light
		case "opaque", "maskable", "macos":
			s.Art, s.Back = &light, behind
		case "adaptive-background":
			s.Art, s.Back = &square, behind
		case "adaptive-foreground":
			s.Art = &letter
		case "dark", "tinted":
			s.Art = &alone
		case "monochrome":
			s.Figure = &figure
		case "feature":
			s.Art, s.Back = &light, back
			if logo, ok := k.pick("logo", "light"); ok {
				f := drawn(logo, "light")
				s.Art, s.Figure = nil, &f
			}
		case "svg":
			s.Art = &light
			if light.Monogram {
				s.Figure = &dark
			}
		case "ico", "icns":
			for _, f := range r.frames {
				s.Frames = append(s.Frames, specs[f].key())
			}
		}
		specs[r.name] = s
	}
	return specs
}

// setKey digests the keys of a whole plan.
func setKey(specs map[string]spec) string {
	h := sha256.New()
	for _, r := range recipes {
		h.Write([]byte(r.name + "\x00" + specs[r.name].key() + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// makeOutputs makes the outputs of k, reusing each output of prev whose key
// is the same, and stores the files it makes.
func (c *catalog) makeOutputs(prev map[string]output, k kit) (map[string]output, error) {
	reuse := make(map[string]output, len(prev))
	for _, o := range prev {
		reuse[o.Key] = o
	}
	specs := k.plan()
	out := make(map[string]output, len(recipes))
	var todo []string
	for _, r := range recipes {
		if o, ok := reuse[specs[r.name].key()]; ok {
			out[r.name] = o
		} else {
			todo = append(todo, r.name)
		}
	}
	if len(todo) == 0 {
		return out, nil
	}
	m, err := c.newMaker(specs)
	if err != nil {
		return nil, err
	}
	defer m.release()
	files := map[string][]byte{}
	for _, name := range todo {
		o, data, err := m.output(name)
		if err != nil {
			return nil, err
		}
		if o.Missing == "" {
			files[o.SHA256] = data
		}
		out[name] = o
	}
	if err := c.failures.Err(); err != nil {
		return nil, err
	}
	if err := c.verify(); err != nil {
		return nil, err
	}
	for _, sha := range slices.Sorted(maps.Keys(files)) {
		if err := c.files.PutImmutable(c.ctx, outputKey(c.starter.AccountID, sha), files[sha]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// withOutputs returns k with its outputs, made anew where what they are made
// from changed since prev, and stored. Without the instance's file store, a
// kit holds none, and its outputs are made when read, as the starter's are.
func (c *catalog) withOutputs(prev map[string]output, k kit) (kit, error) {
	if c.files == nil {
		k.Outputs = nil
		return k, nil
	}
	outputs, err := c.makeOutputs(prev, k)
	if err != nil {
		return kit{}, err
	}
	k.Outputs = outputs
	return k, nil
}

// computed remembers the outputs of kits whose outputs are not stored, such
// as an account's starter, by everything they are made from.
var computed = struct {
	sync.Mutex
	order []string
	sets  map[string]map[string]output
}{sets: map[string]map[string]output{}}

const maxComputed = 16

// outputsOf returns a kit's outputs: those stored with it, or else those it
// would have, made without storing them.
func (c *catalog) outputsOf(k kit) (map[string]output, error) {
	if len(k.Outputs) > 0 {
		return k.Outputs, nil
	}
	specs := k.plan()
	key := setKey(specs)
	if set, ok := recall(key); ok {
		return set, nil
	}
	m, err := c.newMaker(specs)
	if err != nil {
		return nil, err
	}
	defer m.release()
	set := make(map[string]output, len(recipes))
	for _, r := range recipes {
		if set[r.name], _, err = m.output(r.name); err != nil {
			return nil, err
		}
	}
	remember(key, set)
	return set, nil
}

func recall(key string) (map[string]output, bool) {
	computed.Lock()
	defer computed.Unlock()
	set, ok := computed.sets[key]
	return set, ok
}

// remember keeps a set of outputs, forgetting the oldest beyond maxComputed.
func remember(key string, set map[string]output) {
	computed.Lock()
	defer computed.Unlock()
	if _, ok := computed.sets[key]; ok {
		return
	}
	if len(computed.order) >= maxComputed {
		delete(computed.sets, computed.order[0])
		computed.order = computed.order[1:]
	}
	computed.order = append(computed.order, key)
	computed.sets[key] = set
}

// listOutputs answers with the outputs of a kit, current or at a revision.
func (c *catalog) listOutputs(args map[string]any) (map[string]any, error) {
	found, err := c.resolve(args)
	if err != nil {
		return nil, err
	}
	k := found[0]
	outputs, err := c.outputsOf(k)
	if err != nil {
		return nil, err
	}
	list := make(map[string]any, len(outputs))
	for name, o := range outputs {
		list[name] = o.answer()
	}
	withOverrides(k, list)
	return map[string]any{"accountId": k.AccountID, "kitId": k.ID, "revision": k.Revision, "outputs": list}, nil
}

var noOutput = invalid("brand output unavailable in this kit")

// readOutput answers with one output and a part of its file, of at most
// 2 MiB, from the kit's current revision or the one named.
func (c *catalog) readOutput(args map[string]any) (map[string]any, error) {
	id, err := kitID(text(args, "kitId"))
	if err != nil {
		return nil, err
	}
	var k kit
	if _, pinned := args["revision"]; pinned {
		k, err = c.readRevision(id, text(args, "revision"))
	} else {
		k, err = c.read(id)
	}
	if err != nil {
		return nil, err
	}
	name := text(args, "name")
	var o output
	var data []byte
	if len(k.Outputs) > 0 {
		var ok bool
		if o, ok = k.Outputs[name]; !ok {
			return nil, noOutput
		}
	} else {
		if _, ok := recipeNamed[name]; !ok {
			return nil, noOutput
		}
		m, err := c.newMaker(k.plan())
		if err != nil {
			return nil, err
		}
		o, data, err = m.output(name)
		m.release()
		if err != nil {
			return nil, err
		}
	}
	if o.Missing != "" {
		return nil, invalid("brand output unavailable in this kit: " + o.Missing)
	}
	offset, err := offsetIn(args, o.Size)
	if err != nil {
		return nil, err
	}
	if data == nil {
		if data, err = c.stored(outputKey(c.starter.AccountID, o.SHA256), o.SHA256, o.Size); err != nil {
			return nil, err
		}
	}
	row := o.answer()
	withOverrides(k, map[string]any{name: row})
	row["accountId"], row["kitId"], row["revision"], row["name"] = k.AccountID, k.ID, k.Revision, name
	row["content"] = base64.StdEncoding.EncodeToString(data[offset:min(offset+maxReadBytes, len(data))])
	row["offset"] = offset
	return row, nil
}

// offsetIn reads where a part starts: at the offset given, inside a file of
// size bytes, or at the start.
func offsetIn(args map[string]any, size int64) (int, error) {
	raw, set := args["offset"]
	if !set {
		return 0, nil
	}
	n, ok := number(raw)
	if !ok || n != math.Trunc(n) || n < 0 || n >= float64(size) {
		return 0, invalid("expected an offset inside the file")
	}
	return int(n), nil
}
