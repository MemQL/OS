// Command os-fleet-measure benchmarks synthetic cases against an already
// installed loopback model. It never downloads, logs in or calls an instance.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/MemQL/OS/cmd/os-fleet-measure/standin"
	"github.com/MemQL/OS/fleet/machine/measure"
	"github.com/MemQL/OS/fleet/machine/modelcall"
)

const folder = "cmd/os-fleet-measure/standin/cases"

func localModel(name string) bool {
	return regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9._-]*:[0-9]+[bB](-[qQ][0-9A-Za-z_]+)?$`).MatchString(name)
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	suggestion := flag.Bool("suggestion", false, "ask for one allowed edit instead of all settings")
	wizard := flag.Bool("wizard", false, "measure only the synthetic appearance edits")
	write := flag.Bool("write-cases", false, "refresh synthetic cases without contacting a model")
	model := flag.String("model", "", "installed model tag")
	cold := flag.Int("cold", 1, "cold calls per kind")
	warm := flag.Int("warm", 1, "warm passes")
	one := flag.String("case", "", "one named case")
	port := flag.Int("port", 11434, "loopback port")
	flag.Parse()
	if (*wizard && *suggestion) || (*write && (*wizard || *suggestion)) {
		return fmt.Errorf("select a single suite")
	}
	if *write {
		cases, err := standin.Build(os.DirFS("."))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(folder, 0755); err != nil {
			return err
		}
		for i, c := range cases {
			b, err := json.MarshalIndent(c, "", "  ")
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(folder, fmt.Sprintf("%02d-%s.json", i+1, c.ID)), append(b, '\n'), 0644); err != nil {
				return err
			}
		}
		return nil
	}
	if !localModel(*model) || *port < 1024 || *port > 65535 {
		return fmt.Errorf("specify an installed local model and a loopback port")
	}
	var cases []measure.Case
	var err error
	if *suggestion {
		cases, err = standin.SuggestionCases()
	} else if *wizard {
		cases, err = standin.WizardCases()
	} else {
		cases, err = measure.LoadCases(os.DirFS("."), folder)
	}
	if err != nil {
		return err
	}
	if *one != "" {
		var named []measure.Case
		for _, c := range cases {
			if c.ID == *one {
				named = append(named, c)
			}
		}
		if len(named) == 0 {
			return fmt.Errorf("unknown case")
		}
		cases = named
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", *port)
	client := &http.Client{Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	rt := measure.NewOllama(base, client)
	ver, err := rt.Version(ctx)
	if err != nil {
		return err
	}
	info, err := rt.Describe(ctx, *model)
	if err != nil {
		return err
	}
	if info.DiskBytes <= 0 || strings.Contains(strings.ToLower(info.Format), "cloud") {
		return fmt.Errorf("model must be installed on disk")
	}
	if _, ok, err := rt.Loaded(ctx, *model); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("model already in use")
	}
	defer func() {
		timeout, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := rt.Unload(timeout, *model); err != nil {
			fmt.Fprintln(os.Stderr, "unload failed", err)
		}
	}()
	runner := measure.Runner{Client: modelcall.NewOllama(base, client), Runtime: rt, Judges: standin.Judges}
	report, err := runner.Run(ctx, cases, measure.Options{Model: *model, Cold: *cold, Warm: *warm, ContextTokens: 8192, MaxOutputTokens: 2048, Seed: 7, Progress: func(c measure.Call) {
		fmt.Fprintf(os.Stderr, "%s pass %d %.2fs passed=%t preference=%t fallback=%t\n", c.Case, c.Pass, c.Seconds, c.Passed, c.Did, c.SchemaInPrompt)
	}})
	if err != nil {
		return err
	}
	info.Loaded = report.Model.Loaded
	report.Model = info
	report.Runtime = measure.RuntimeIs{Name: "ollama", API: "/api/chat", Version: ver}
	report.Machine = measure.Machine{System: runtime.GOOS, Chip: runtime.GOARCH}
	if err := measure.WriteText(os.Stderr, report); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}
