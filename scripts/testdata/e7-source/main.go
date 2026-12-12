// This local fixture serves the two read-only GitHub API responses the E7
// acceptance test needs. It accepts only its disposable repository token.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/subtle"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"
)

const revision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const manifest = "formatVersion: 1\nname: sample\ndeployables:\n  - name: web\n    kind: static\n    path: web\n    deployment: {slug: e7-sample}\n"

func archive() ([]byte, error) {
	var data bytes.Buffer
	z := gzip.NewWriter(&data)
	t := tar.NewWriter(z)
	for _, f := range []struct{ name, body string }{{"memql-package.yaml", manifest}, {"web/dist/index.html", "published on the local cluster"}} {
		if err := t.WriteHeader(&tar.Header{Name: "sample-" + revision + "/" + f.name, Mode: 0644, Size: int64(len(f.body))}); err != nil {
			return nil, err
		}
		if _, err := io.WriteString(t, f.body); err != nil {
			return nil, err
		}
	}
	if err := t.Close(); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

func main() {
	token, err := os.ReadFile("/fixture/token")
	if err != nil || len(token) == 0 {
		log.Fatal("source fixture token unavailable")
	}
	data, err := archive()
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/example/sample/commits/main", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"sha":"%s"}`, revision)
	})
	mux.HandleFunc("GET /repos/example/sample/tarball/"+revision, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(data)
	})
	s := &http.Server{Addr: ":8443", ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte("Bearer "+string(token)), []byte(r.Header.Get("Authorization"))) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})}
	log.Fatal(s.ListenAndServeTLS("/fixture/tls.crt", "/fixture/tls.key"))
}
