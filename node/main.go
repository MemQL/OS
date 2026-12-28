// The node program of an instance: the engine and the Go sides of its apps.
package main

import (
	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/internal/accessworker"
	"github.com/MemQL/OS/internal/commercecli"
	"github.com/MemQL/OS/internal/pipelineworker"
	"os"

	_ "github.com/MemQL/OS/assistantdoor"
	_ "github.com/MemQL/OS/branding"
	_ "github.com/MemQL/OS/campaigns"
	_ "github.com/MemQL/OS/commerceapp"
	_ "github.com/MemQL/OS/deployables"
	_ "github.com/MemQL/OS/discovery/reads"
	_ "github.com/MemQL/OS/email"
	_ "github.com/MemQL/OS/fleet"
	_ "github.com/MemQL/OS/interface/store"
	_ "github.com/MemQL/OS/people"
	_ "github.com/MemQL/OS/pipelines"
	_ "github.com/MemQL/OS/wholesale"
	_ "github.com/MemQL/OS/work"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "commerce-reader" {
		commercecli.Worker()
		return
	}
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "pipeline-worker":
			os.Exit(pipelineworker.Main())
		case "pipeline-ready":
			if !pipelineworker.Ready() {
				os.Exit(1)
			}
			return
		case "wholesale-access":
			accessworker.Main()
		}
	}
	app.Main()
}
