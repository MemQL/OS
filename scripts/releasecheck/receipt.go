package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Retire only a prior verification receipt. A failed run, including one
// interrupted after cluster creation, must leave nothing eligible for promotion.
func retireReceipt(output string, inputs ...string) error {
	dest, err := os.Lstat(output)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !dest.Mode().IsRegular() {
		return errors.New("receipt output must be a regular file")
	}
	for _, input := range inputs {
		if info, err := os.Stat(input); err == nil && os.SameFile(info, dest) {
			return errors.New("receipt output collides with a pins file")
		}
	}
	data, err := os.ReadFile(output)
	if err != nil {
		return err
	}
	var previous map[string]json.RawMessage
	if err := json.Unmarshal(data, &previous); err != nil || len(previous) != 2 || checkPins("engine", previous["engine"]) != nil || checkPins("os", previous["os"]) != nil {
		return errors.New("refusing to replace a file that is not a release verification receipt")
	}
	return os.Remove(output)
}

func withSnapshots(engine, app, output string, verify func(engine, app string) error) error {
	if output != "" {
		if !filepath.IsAbs(output) {
			return errors.New("D8_VERIFICATION must be an absolute path")
		}
		lock := output + ".lock"
		if err := os.Mkdir(lock, 0700); err != nil {
			return fmt.Errorf("lock verification receipt: %w", err)
		}
		defer os.Remove(lock)
		if err := retireReceipt(output, engine, app); err != nil {
			return err
		}
	}
	if !filepath.IsAbs(engine) {
		return errors.New("D8_ENGINE_PINS must name an absolute input file")
	}
	if !filepath.IsAbs(app) {
		return errors.New("D8_OS_PINS must name an absolute input file")
	}
	temp, err := os.MkdirTemp("", "memql-release-pins-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	pins := make(map[string]json.RawMessage)
	for product, path := range map[string]string{"engine": engine, "os": app} {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := checkPins(product, data); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(temp, product+".json"), data, 0400); err != nil {
			return err
		}
		pins[product] = data
	}
	if err := verify(filepath.Join(temp, "engine.json"), filepath.Join(temp, "os.json")); err != nil {
		return err
	}
	if output == "" {
		return nil
	}
	file, err := os.CreateTemp(filepath.Dir(output), ".memql-verified-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	enc := json.NewEncoder(file)
	enc.SetIndent("", "  ")
	if err := enc.Encode(pins); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// A hard link publishes the complete file atomically, without replacing a
	// file created at the destination by some other process during the proof.
	return os.Link(file.Name(), output)
}
