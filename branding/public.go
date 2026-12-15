package branding

import (
	"context"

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

// publicMark is a mark as anyone may see it.
type publicMark struct {
	MediaType string `json:"mediaType"`
	Data      []byte `json:"data"` // standard base64, as encoding/json writes bytes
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
