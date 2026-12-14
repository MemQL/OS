package screen_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/screen"
)

func FuzzParseArrangement(f *testing.F) {
	s := addPasskey(f)
	a, err := json.Marshal(baseA(f))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(a)
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`[]`))
	f.Add([]byte(strings.Repeat("a", 9000)))
	f.Add([]byte(strings.Repeat(`{"a":`, 200) + "1" + strings.Repeat("}", 200)))
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := screen.ParseArrangement(data)
		if err != nil {
			return
		}
		if screen.Check(got, s) != nil {
			return
		}
		if screen.Normalize(got, s).ID() != got.ID() {
			t.Fatal("Normalize changed an arrangement that passed Check")
		}
		out, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) > 8192 {
			t.Fatalf("an arrangement that passed Check is %d bytes", len(out))
		}
	})
}
