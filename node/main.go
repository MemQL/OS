// The node program of an instance: the engine and the Go sides of its apps.
package main

import (
	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/internal/commercecli"
	"os"

	_ "github.com/MemQL/OS/branding"
	_ "github.com/MemQL/OS/campaigns"
	_ "github.com/MemQL/OS/commerceapp"
	_ "github.com/MemQL/OS/deployables"
	_ "github.com/MemQL/OS/email"
	_ "github.com/MemQL/OS/fleet"
	_ "github.com/MemQL/OS/interface/store"
	_ "github.com/MemQL/OS/pipelines"
	_ "github.com/MemQL/OS/wholesale"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "commerce-reader" {
		commercecli.Worker()
		return
	}
	app.Main()
}
