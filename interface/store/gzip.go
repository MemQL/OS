package store

import (
	"bytes"
	"compress/gzip"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// smallest is the size from which a body is gzipped: a smaller one is sent
// as it is.
const smallest = 1024

// acceptsGzip says whether the Accept-Encoding header, all its lines, lists
// gzip with a weight above 0. When gzip is named more than once, the highest
// weight wins.
func acceptsGzip(lines []string) bool {
	best := 0.0
	for _, line := range lines {
		for _, part := range strings.Split(line, ",") {
			name, params, _ := strings.Cut(part, ";")
			if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
				continue
			}
			q := 1.0
			for _, p := range strings.Split(params, ";") {
				key, value, _ := strings.Cut(strings.TrimSpace(p), "=")
				if strings.EqualFold(strings.TrimSpace(key), "q") {
					var err error
					if q, err = strconv.ParseFloat(strings.TrimSpace(value), 64); err != nil {
						q = 0
					}
				}
			}
			best = max(best, q)
		}
	}
	return best > 0
}

// gzipped is the body compressed at the level given, with a writer of its
// own: for what is compressed once and kept.
func gzipped(body []byte, level int) []byte {
	var out bytes.Buffer
	w, err := gzip.NewWriterLevel(&out, level)
	if err != nil {
		panic(err) // only for a level that is not one
	}
	_, _ = w.Write(body) // a write to memory does not fail
	_ = w.Close()
	return out.Bytes()
}

// compressors are gzip writers at the default level, reused from answer to
// answer: a new writer costs about 800 KB.
var compressors = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// compressions counts the bodies compress has compressed, for the tests.
var compressions atomic.Int64

// compress is the body gzipped at the default level, by a reused writer,
// which goes back to the pool holding no answer's buffer.
func compress(body []byte) []byte {
	compressions.Add(1)
	w := compressors.Get().(*gzip.Writer)
	defer func() {
		w.Reset(io.Discard)
		compressors.Put(w)
	}()
	var out bytes.Buffer
	out.Grow(len(body)/4 + 64)
	w.Reset(&out)
	_, _ = w.Write(body) // a write to memory does not fail
	_ = w.Close()
	return out.Bytes()
}
