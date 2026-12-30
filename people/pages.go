package people

// pages.go -- the lists of this app, a page at a time. The Engine answers a company
// whole, so a page is a part of that answer and costs the same as all of it. It is for
// whoever reads: the door for assistants cuts off a longer one.

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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
// pages moves nobody else. The marker of the next page has the ids of the last rows and no
// name or address, since it is sent on and written down where the rows are not.
type place [3]string

// placeIn is the place of a row. Of a long name the beginning is enough, with the id.
func placeIn(part, name, id string) place {
	letters := []rune(strings.ToLower(name))
	return place{part, string(letters[:min(len(letters), 60)]), id}
}

func (p place) compare(other place) int { return slices.Compare(p[:], other[:]) }

// check tells whether a row still stands where it stood, and nothing of its name.
func (p place) check() string {
	sum := sha256.Sum256([]byte(strings.Join(p[:], "\x00")))
	return hex.EncodeToString(sum[:2])
}

// remembered is how many rows of a page its marker has. One of them is enough to go on, so all of
// them have to go or get another name before the list has to be read anew.
const remembered = 12

// marker is where a page ended, as whoever reads sends it back.
func marker(parts ...string) (string, error) {
	data, err := json.Marshal(parts)
	return base64.RawURLEncoding.EncodeToString(data), err
}

var errNoSuchPage = invalid("no page starts there; read the list from its beginning")

// pageAfter is the marker that a call of a list names, and nil where it names none.
func pageAfter(args map[string]any) (after []string, err error) {
	sent, has := args["after"]
	if len(args) > 1 || len(args) == 1 && !has {
		return nil, invalid("an input that this list does not take")
	}
	if !has {
		return nil, nil
	}
	text, _ := sent.(string)
	data, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || json.Unmarshal(data, &after) != nil || len(after) == 0 || len(after)%2 != 0 {
		return nil, errNoSuchPage
	}
	return after, nil
}

// row is one of a list. show answers it, which is asked for only on its own page.
type row struct {
	place place
	show  func() any
}

// begins is where the page after a marker begins: behind the last row of the page before that still
// stands where it stood.
func begins(rows []row, after []string) (int, error) {
	if after == nil {
		return 0, nil
	}
	for i := len(rows) - 1; i >= 0; i-- {
		for stood := range slices.Chunk(after, 2) {
			if stood[0] == rows[i].place[2] && stood[1] == rows[i].place.check() {
				return i + 1, nil
			}
		}
	}
	return 0, errNoSuchPage
}

// page is the rows after a marker, as many as one page has, and the marker of the next
// page when there is one.
func page(name string, rows []row, after []string) (map[string]any, error) {
	slices.SortFunc(rows, func(a, b row) int { return a.place.compare(b.place) })
	start, err := begins(rows, after)
	if err != nil {
		return nil, err
	}
	shown, size := []json.RawMessage{}, 0
	out := map[string]any{}
	for i, r := range rows[start:] {
		data, err := json.Marshal(r.show())
		if err != nil {
			return nil, err
		}
		if size += len(data) + 1; i > 0 && (i == rowsOfAPage || size > bytesOfAPage) {
			var last []string
			for _, r := range rows[max(start, start+i-remembered) : start+i] {
				last = append(last, r.place[2], r.place.check())
			}
			if out["next"], err = marker(last...); err != nil {
				return nil, err
			}
			break
		}
		shown = append(shown, data)
	}
	out[name] = shown
	return out, nil
}
