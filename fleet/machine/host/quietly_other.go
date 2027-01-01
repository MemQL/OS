//go:build !windows

package host

import "os/exec"

func quietly(*exec.Cmd) {}
