package pipelines

import (
	"context"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/goeson"
)

// What becomes of the repositories and builds of somebody who has left. The websites stay as they
// are, whatever is said here.
func init() {
	goeson.Register("pipelines", goesOn)
	goeson.RegisterStill("pipelines", standsStill)
}

func goesOn(ctx context.Context, db goeson.Reader, people []string, add func(string, memql.GoesOn)) error {
	sources, err := goeson.Rows(ctx, db, packageConcept, people, "ownerUserId", "connectedBy")
	if err != nil {
		return err
	}
	for _, source := range sources {
		if source.Text("status") != "active" {
			continue
		}
		thing := memql.GoesOn{Kind: "repository", ID: source.ID, Name: called(source)}
		switch through := memql.BareShortId(ReadBy(source.Fields)); {
		case source.Text("credentialId") != "":
			thing.Kind = goeson.Connection
			thing.Says = "These repositories are read with their GitHub. The websites stay online, and nothing new is built until somebody else connects them."
			add(through, thing)
		case source.Fields["autoDeploy"] == true:
			thing.Says = "These repositories go on building on their own."
			add(source.Person("ownerUserId"), thing)
		}
	}
	builds, err := goeson.Rows(ctx, db, deploymentConcept, people, "requestedBy")
	if err != nil {
		return err
	}
	for _, build := range builds {
		if !underWay(build.Fields) {
			continue
		}
		name, err := goeson.Named(ctx, db, packageConcept, build.Text("packageId"), "name")
		if err != nil {
			return err
		}
		add(build.Person("requestedBy"), memql.GoesOn{Kind: "build", ID: build.ID, Name: name,
			Says: "These builds end, unless they are being published already."})
	}
	return nil
}

// called is the name of a source, and its address without the host while it has none.
func called(source goeson.Row) string {
	if name := source.Text("name"); name != "" {
		return name
	}
	return strings.TrimPrefix(source.Text("repoUrl"), "https://github.com/")
}

// standsStill are the repositories that can't be read with the connection that they have: the
// check of the sources has found that, or whoever connected them is off the team.
func standsStill(ctx context.Context, db goeson.Reader, gone []string) ([]goeson.Still, error) {
	sources, err := goeson.Marked(ctx, db, packageConcept, "connectionEnded")
	if err != nil {
		return nil, err
	}
	theirs, err := goeson.Rows(ctx, db, packageConcept, gone, "ownerUserId", "connectedBy")
	if err != nil {
		return nil, err
	}
	var all []goeson.Still
	for _, source := range append(sources, theirs...) {
		through, why := memql.BareShortId(ReadBy(source.Fields)), EndedReason(source.Fields)
		if why == "" {
			if source.Text("credentialId") == "" || !slices.Contains(gone, through) {
				continue
			}
			why = "whoever connected it is off the team"
		}
		if source.Text("status") != "active" || slices.ContainsFunc(all, func(one goeson.Still) bool { return one.ID == source.ID }) {
			continue
		}
		all = append(all, goeson.Still{Person: through, Concept: packageConcept, GoesOn: memql.GoesOn{Kind: goeson.Connection, ID: source.ID, Name: called(source),
			Says: "This repository can't be read: " + why + ". The websites stay online, and nothing new is built until somebody connects it."}})
	}
	return all, nil
}
