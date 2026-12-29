package people

// pages.go -- the lists of this app, a page at a time. The Engine answers a company
// whole, so a page is a part of that answer and costs the same as all of it. It is for
// whoever reads: the door for assistants cuts off a longer one.

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
)

// A page ends after so many rows, or with the row that would make its rows longer than
// so many bytes. The door gives on 100,000 at most.
const (
	rowsOfAPage  = 200
	bytesOfAPage = 80_000
)

// place is where a row stands in its list: a word for its part of the list, its name
// and its id. It hangs on nothing but the row, so whoever comes or goes between two
// pages moves nobody else. The next page is what stands behind the last one's place,
// also when that row is gone by then.
type place [3]string

// placeIn is the place of a row. Of a long name the beginning is enough, with the id.
func placeIn(part, name, id string) place {
	letters := []rune(strings.ToLower(name))
	return place{part, string(letters[:min(len(letters), 60)]), id}
}

func (p place) compare(other place) int { return slices.Compare(p[:], other[:]) }

// marker is the place as whoever reads sends it back.
func (p place) marker() (string, error) {
	data, err := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(data), err
}

// placeOf is the place that a marker is for.
func placeOf(marker any) (p place, err error) {
	text, _ := marker.(string)
	data, err := base64.RawURLEncoding.DecodeString(text)
	var parts []string
	if err != nil || json.Unmarshal(data, &parts) != nil || len(parts) != len(p) {
		return p, invalid("no page starts there")
	}
	return place(parts), nil
}

// pageAfter is the place that a call of a list names, and the first where it names none.
func pageAfter(args map[string]any) (after place, err error) {
	marker, sent := args["after"]
	if sent {
		after, err = placeOf(marker)
	}
	if err == nil && (len(args) > 1 || len(args) == 1 && !sent) {
		err = invalid("an input that this list does not take")
	}
	return after, err
}

// row is one of a list. show answers it, which is asked for only on its own page.
type row struct {
	place place
	show  func() any
}

// page is the rows after a place, as many as one page has, and the marker of the next
// page when there is one.
func page(name string, rows []row, after place) (map[string]any, error) {
	slices.SortFunc(rows, func(a, b row) int { return a.place.compare(b.place) })
	start := 0
	for start < len(rows) && rows[start].place.compare(after) <= 0 {
		start++
	}
	shown, size := []json.RawMessage{}, 0
	out := map[string]any{}
	for i, r := range rows[start:] {
		data, err := json.Marshal(r.show())
		if err != nil {
			return nil, err
		}
		if size += len(data) + 1; i > 0 && (i == rowsOfAPage || size > bytesOfAPage) {
			if out["next"], err = rows[start+i-1].place.marker(); err != nil {
				return nil, err
			}
			break
		}
		shown = append(shown, data)
	}
	out[name] = shown
	return out, nil
}
