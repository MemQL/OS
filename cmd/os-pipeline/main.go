// Command os-pipeline runs a project archive in an explicitly selected local
// Kubernetes namespace. It does not connect a repository or report to GitHub.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/MemQL/OS/pipelines"
)

func main() {
	var r pipelines.Runner
	var path string
	flag.StringVar(&r.Kubeconfig, "kubeconfig", "", "absolute path of the operator's kubeconfig")
	flag.StringVar(&r.Context, "context", "", "explicit cluster context")
	flag.StringVar(&r.Namespace, "namespace", "", "dedicated namespace with enforced deny-all network policy")
	flag.StringVar(&r.Records, "records", "", "absolute path of an existing private directory for run results")
	flag.StringVar(&r.Image, "image", "", "preloaded worker image by digest, with a shell and tar")
	flag.StringVar(&path, "archive", "", "repository snapshot as a .tar.gz archive")
	flag.Parse()
	if flag.NArg() != 0 || path == "" {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	rc := run(ctx, r, path)
	cancel()
	os.Exit(rc)
}

func run(ctx context.Context, r pipelines.Runner, path string) int {
	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot open repository archive")
		return 1
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, pipelines.PipelineArchiveLimit+1))
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read repository archive")
		return 1
	}
	result, err := r.Run(ctx, data)
	if result != nil {
		if json.NewEncoder(os.Stdout).Encode(map[string]string{"id": result.ID, "status": result.Status}) != nil {
			return 1
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
