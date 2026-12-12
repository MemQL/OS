// This local fixture serves read-only repository revisions and archives. It
// accepts only its disposable repository token.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"
)

const manifest = "formatVersion: 1\nname: sample\ndeployables:\n  - name: web\n    kind: static\n    path: web\n    deployment: {slug: e7-sample}\n"

func sampleArchive(pagePath string) (string, []byte, error) {
	page := os.Getenv("I1_SITE_MARKER")
	if page == "" {
		page = "published on the local cluster"
	}
	digest := sha256.Sum256([]byte(manifest + "\x00" + pagePath + "\x00" + page))
	revision := fmt.Sprintf("%x", digest[:20])
	data, err := archive(pagePath, page, revision)
	return revision, data, err
}

func archive(pagePath, page, revision string) ([]byte, error) {
	var data bytes.Buffer
	z := gzip.NewWriter(&data)
	t := tar.NewWriter(z)
	for _, f := range []struct{ name, body string }{{"memql-package.yaml", manifest}, {pagePath, page}} {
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

func sourceRoutes() (http.Handler, error) {
	mux := http.NewServeMux()
	for branch, pagePath := range map[string]string{"main": "web/dist/index.html", "incomplete": "orphaned/index.html"} {
		revision, data, err := sampleArchive(pagePath)
		if err != nil {
			return nil, err
		}
		mux.HandleFunc("GET /repos/example/sample/commits/"+branch, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"sha":"%s"}`, revision)
		})
		mux.HandleFunc("GET /repos/example/sample/tarball/"+revision, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(data)
		})
	}
	return mux, nil
}

func main() {
	token, err := os.ReadFile("/fixture/token")
	if err != nil || len(token) == 0 {
		log.Fatal("source fixture token unavailable")
	}
	mux, err := sourceRoutes()
	if err != nil {
		log.Fatal(err)
	}
	s := &http.Server{Addr: ":8443", ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte("Bearer "+string(token)), []byte(r.Header.Get("Authorization"))) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})}
	log.Fatal(s.ListenAndServeTLS("/fixture/tls.crt", "/fixture/tls.key"))
}
