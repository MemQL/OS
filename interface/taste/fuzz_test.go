package taste_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/taste"
)

func FuzzParse(f *testing.F) {
	f.Add([]byte(`{"v":1,"looks":{"tonal":2,"glass":-0.33},"traits":{"frame=split":1,"surface=plain":1.67},"ways":{"list":"rows"}}`))
	f.Add([]byte(`{"v":1}`))
	f.Add([]byte(`{"v":1,"looks":{"tonal":1e-7},"traits":{"align=center":-50}}`))
	f.Add([]byte(`{"v":1,"looks":{"tonal":1,"tonal":2},"LOOKS":{}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`[]`))
	f.Add([]byte(strings.Repeat("a", 9000)))
	f.Add([]byte(strings.Repeat(`{"a":`, 200) + "1" + strings.Repeat("}", 200)))
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := taste.Parse(data, known)
		if err != nil {
			return
		}
		if got.Looks == nil || got.Traits == nil || got.Ways == nil {
			t.Fatal("an accepted taste has a nil map")
		}
		out, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := taste.Parse(out, known); err != nil {
			t.Fatalf("an accepted taste, marshalled again, is refused: %v\n%s", err, out)
		}
		again, err := taste.Parse(got.JSON(), known)
		if err != nil {
			t.Fatalf("an accepted taste's JSON is refused: %v\n%s", err, got.JSON())
		}
		if !bytes.Equal(again.JSON(), got.JSON()) {
			t.Fatalf("JSON changed when read again: %s then %s", got.JSON(), again.JSON())
		}
	})
}

func FuzzParsePicks(f *testing.F) {
	f.Add([]byte(`[{"kind":"list","step":"layout","shown":["rows","cards"],"chosen":"cards"},{"kind":"form","step":"style","shown":["tonal"],"chosen":null}]`))
	f.Add([]byte(`[]`))
	f.Add([]byte(`[{"kind":"list","Kind":"x","step":"room","shown":["a","a"],"chosen":null}]`))
	f.Add([]byte(`[{"kind":"list","step":"room","shown":["rows"],"chosen":"rows"}]`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(strings.Repeat("[", 9000)))
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := taste.ParsePicks(data)
		if err != nil {
			return
		}
		out, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := taste.ParsePicks(out); err != nil {
			t.Fatalf("accepted picks, marshalled again, are refused: %v\n%s", err, out)
		}
		again, err := taste.ParsePicks(taste.PicksJSON(got))
		if err != nil {
			t.Fatalf("accepted picks' JSON is refused: %v\n%s", err, taste.PicksJSON(got))
		}
		if !bytes.Equal(taste.PicksJSON(again), taste.PicksJSON(got)) {
			t.Fatalf("JSON changed when read again: %s then %s", taste.PicksJSON(got), taste.PicksJSON(again))
		}
	})
}
