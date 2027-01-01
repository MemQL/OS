package setup

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// An Ollama that is ended while it writes down how far its pieces are leaves some of them
// empty. It says "EOF" of such a download, for ever.
func TestADownloadThatOllamaCannotGoOnWith(t *testing.T) {
	const size, total = 100, 350
	whole := map[int64]piece{0: {0, 0, size, 40}, 1: {1, 100, size, 100}, 2: {2, 200, size, 7}, 3: {3, 300, 50, 9}}
	none := map[int64]piece{}
	lost := func(which ...int64) map[int64]piece {
		m := maps.Clone(whole)
		for _, n := range which {
			p := m[n]
			p.Completed = 0
			m[n] = p
		}
		return m
	}
	for what, c := range map[string]struct {
		empty []int64
		file  int64
		want  map[int64]piece
	}{
		"nothing is wrong":       {nil, total, whole},
		"one in the middle":      {[]int64{1}, total, lost(1)},
		"the first and the last": {[]int64{0, 3}, total, lost(0, 3)},
		"only the first is left": {[]int64{1, 2, 3}, total, lost(1, 2, 3)},
		"only the last is left":  {[]int64{0, 1, 2}, total, lost(0, 1, 2)},
		"none is left":           {[]int64{0, 1, 2, 3}, total, none},
		"the file is another":    {[]int64{1}, 90, none},
	} {
		o := Ollama{Folder: t.TempDir()}
		file := filepath.Join(o.models(), "blobs", "sha256-ab-partial")
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, make([]byte, c.file), 0600); err != nil {
			t.Fatal(err)
		}
		for n, p := range whole {
			// As Ollama writes them.
			text := fmt.Sprintf("{\"N\":%d,\"Offset\":%d,\"Size\":%d,\"Completed\":%d}\n", p.N, p.Offset, p.Size, p.Completed)
			for _, e := range c.empty {
				if e == n {
					text = ""
				}
			}
			if err := os.WriteFile(fmt.Sprintf("%s-%d", file, n), []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
		}
		o.mend()
		got := o.pieces()[file]
		if !maps.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", what, got, c.want)
		}
		if _, err := os.Stat(file); (err == nil) != (len(c.want) > 0) {
			t.Errorf("%s: the download itself: %v", what, err)
		}
	}
}
