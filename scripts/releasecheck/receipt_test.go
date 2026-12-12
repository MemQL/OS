package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerificationReceipt(t *testing.T) {
	dir := t.TempDir()
	engine, app, receipt := filepath.Join(dir, "engine.json"), filepath.Join(dir, "os.json"), filepath.Join(dir, "receipt.json")
	ep, _ := json.Marshal(map[string]string{"api": ref("api"), "identity": ref("identity"), "database": ref("database")})
	op, _ := json.Marshal(map[string]string{"api": ref("os-api"), "identity": ref("os-identity"), "sites": ref("sites"), "workbench": ref("workbench")})
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(engine, ep)
	write(app, op)
	same := func(path string, want []byte) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil || string(b) != string(want) {
			t.Fatal("unexpected snapshot", path, err)
		}
	}
	success := func(e, a string) error {
		if e == engine || a == app {
			t.Fatal("original paths reached the installer")
		}
		if _, err := os.Stat(receipt); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("premature receipt", err)
		}
		write(app, []byte("changed since validation"))
		same(e, ep)
		same(a, op)
		return nil
	}
	if err := withSnapshots(engine, app, receipt, success); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]map[string]string
	if err := json.Unmarshal(raw, &got); err != nil || got["os"]["sites"] != ref("sites") || got["engine"]["database"] != ref("database") {
		t.Fatal("incorrect receipt", err)
	}
	write(app, op)
	failed := errors.New("rollout failed")
	if err := withSnapshots(engine, app, receipt, func(e, a string) error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if _, err := os.Stat(receipt); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed test left a promotion receipt")
	}
	for _, output := range []string{engine, app} {
		if err := withSnapshots(engine, app, output, success); err == nil {
			t.Fatal("overwrote a pin input", output)
		}
	}
	same(engine, ep)
	same(app, op)
	alias := filepath.Join(dir, "input-link")
	if err := os.Link(app, alias); err != nil {
		t.Fatal(err)
	}
	if err := withSnapshots(engine, app, alias, success); err == nil {
		t.Fatal("replaced a hard-linked input")
	}
	write(receipt, raw)
	err = withSnapshots("", app, receipt, success)
	if err == nil || !strings.Contains(err.Error(), "D8_ENGINE_PINS") {
		t.Fatal("expected a missing Engine pins error", err)
	}
	if _, err := os.Stat(receipt); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing input left a stale receipt")
	}
	write(receipt, []byte("unrelated artifact"))
	if err := withSnapshots(engine, app, receipt, success); err == nil {
		t.Fatal("replaced an unrelated file")
	}
	same(receipt, []byte("unrelated artifact"))
}
