package deployables

import (
	"context"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/goeson"
)

// What becomes of the websites that somebody made without a repository. Those of a repository go
// with it, and pipelines tells of them.
func init() { goeson.Register("deployables", goesOn) }

func goesOn(ctx context.Context, db goeson.Reader, people []string, add func(string, memql.GoesOn)) error {
	sites, err := goeson.Rows(ctx, db, "v1:deployables:site", people, "ownerUserId")
	if err != nil {
		return err
	}
	for _, site := range sites {
		if site.Text("status") != "live" || site.Text("packageId") != "" || site.Fields["deleted"] == true {
			continue
		}
		add(site.Person("ownerUserId"), memql.GoesOn{Kind: "website", ID: site.ID, Name: site.Text("hostname"), Says: "These websites stay online."})
	}
	return nil
}
