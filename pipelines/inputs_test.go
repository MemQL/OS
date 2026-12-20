package pipelines

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"testing"
)

func TestScopedPipelineInputs(t *testing.T) {
	for _, inputs := range []string{"[package.txt]", "[missing]", "[deploy]", "[../other]", "[package.txt, package.txt]", "[.]", "[/outside]"} {
		t.Run(inputs, func(t *testing.T) {
			a := runnerArchive(t, strings.Replace(pipelineBlock, "  stages:", "  inputs: "+inputs+"\n  stages:", 1))
			plan, b, err := preparePipeline(a, strings.Repeat("a", 40), runnerImage)
			if inputs != "[package.txt]" {
				if err == nil {
					t.Fatal("unresolved or invalid input allowed")
				}
				return
			}
			if err != nil || len(plan) != 2 {
				t.Fatal("missing scoped plan", err)
			}
			gz, err := gzip.NewReader(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			defer gz.Close()
			tr := tar.NewReader(gz)
			f, err := tr.Next()
			if err != nil || f.Name != "package.txt" {
				t.Fatal("wrong input")
			}
			if _, err = tr.Next(); err != io.EOF {
				t.Fatal("unexpected extra input")
			}
		})
	}
}
