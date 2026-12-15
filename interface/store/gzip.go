package store

import (
	"bytes"
	"compress/gzip"
	"strconv"
	"strings"
)

// acceptsGzip says whether an Accept-Encoding header lists gzip with a
// weight above 0.
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		for _, p := range strings.Split(params, ";") {
			key, value, _ := strings.Cut(strings.TrimSpace(p), "=")
			if strings.EqualFold(strings.TrimSpace(key), "q") {
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				return err == nil && q > 0
			}
		}
		return true
	}
	return false
}

// gzipped is the body compressed at the level given.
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
