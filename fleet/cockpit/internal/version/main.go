// Command version prints the release that the Cockpit build stamps into its bundle.
package main

import (
	"fmt"

	"github.com/MemQL/OS/fleet/machine/contract"
)

func main() { fmt.Println(contract.CockpitVersion) }
