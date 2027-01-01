package main

import (
	"os/exec"

	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

const theWindow = "/dev/tty"

func openPage(address string) error { return exec.Command("/usr/bin/open", address).Run() }

func computerName() string {
	out, err := exec.Command("/usr/sbin/scutil", "--get", "ComputerName").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func keysOf(string) local.Vault { return host.Keychain{Service: host.Cockpit.Keys} }
