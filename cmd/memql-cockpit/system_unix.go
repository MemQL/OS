//go:build unix

package main

import "errors"

// These are of use on Windows only.
func discard(string) {}

func nextWindow(string, string, bool, ...string) error { return errors.ErrUnsupported }
