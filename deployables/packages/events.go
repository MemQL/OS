package packages

import (
	"bytes"
	"context"
	"strings"
)

// Only these codes may cross node boundaries or enter deployment history.
var eventLabels = map[string]string{
	"source": "Source downloaded", "analysis": "Source analysis recorded", "confirm": "Deployment confirmed",
	"build": "Build started", "built": "Build completed", "uploaded": "Bundle stored", "staged": "Candidate staged",
	"typescript": "TypeScript compilation failed", "conflict": "Package manager reported a dependency conflict",
	"deprecated": "Deprecated dependency", "disk": "Insufficient disk space", "memory": "Build ran out of memory",
	"missing": "Missing module", "npm": "Package manager error", "bundle": "Bundle built", "compile": "Compilation failed",
}

func Diagnostic(line string) string {
	text := strings.ToLower(strings.TrimSpace(line))
	switch {
	case strings.Contains(text, "error ts") && strings.Contains(text, ":"):
		return "typescript"
	case strings.Contains(text, "eresolve"):
		return "conflict"
	case strings.HasPrefix(text, "npm warn deprecated"):
		return "deprecated"
	case strings.Contains(text, "enospc"):
		return "disk"
	case strings.Contains(text, "heap out of memory"):
		return "memory"
	case strings.Contains(text, "module not found"), strings.Contains(text, "cannot find module"):
		return "missing"
	case strings.HasPrefix(text, "npm error"), strings.HasPrefix(text, "npm err!"):
		return "npm"
	case strings.HasPrefix(text, "✓ built in "):
		return "bundle"
	case strings.Contains(text, "failed to compile"):
		return "compile"
	}
	return ""
}

func BuildEvent(code string) string { return eventLabels[code] }

type traceKey struct{}

// Trace belongs to a single sequential deployment or worker. Read it after
// the build process (including its stderr writer) has finished.
type Trace struct {
	codes []string
	line  []byte
}

func WithTrace(ctx context.Context) (context.Context, *Trace) {
	t := &Trace{}
	return context.WithValue(ctx, traceKey{}, t), t
}
func Note(ctx context.Context, code string) {
	if t, ok := ctx.Value(traceKey{}).(*Trace); ok {
		t.record(code)
	}
}
func (t *Trace) record(code string) {
	if BuildEvent(code) == "" {
		return
	}
	if len(t.codes) == 16 {
		copy(t.codes, t.codes[1:])
		t.codes = t.codes[:15]
	}
	t.codes = append(t.codes, strings.Clone(code))
}
func (t *Trace) flush() {
	if len(t.line) > 0 {
		t.record(Diagnostic(string(t.line)))
		clear(t.line)
		t.line = t.line[:0]
	}
}

// Write examines at most the first 2 KiB of each line. Retain no raw output.
func (t *Trace) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, done := bytes.Cut(p, []byte{'\n'})
		t.line = append(t.line, line[:min(2048-len(t.line), len(line))]...)
		if done {
			t.flush()
		}
		p = rest
	}
	return n, nil
}
func (t *Trace) Text() string             { t.flush(); return strings.Join(t.codes, "\n") }
func TraceFor(ctx context.Context) *Trace { t, _ := ctx.Value(traceKey{}).(*Trace); return t }
