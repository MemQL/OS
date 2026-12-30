package campaigns

import (
	"context"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/goeson"
)

// What goes on after somebody has left who set it up: it sends as the organization, and in
// nobody's name (unattended.go).
func init() { goeson.Register("campaigns", goesOn) }

func goesOn(ctx context.Context, db goeson.Reader, people []string, add func(string, memql.GoesOn)) error {
	automations, err := goeson.Rows(ctx, db, "v1:campaigns:journey", people, "ownerUserId")
	if err != nil {
		return err
	}
	for _, one := range automations {
		thing := memql.GoesOn{Kind: "automation", ID: one.ID, Name: one.Text("name"), Says: "These automations go on sending, as the organization."}
		if one.Text("status") == "paused" {
			thing.Says = "These automations are paused, and stay so until somebody else turns them on or archives them."
			add(one.Person("ownerUserId"), thing)
			continue
		}
		if one.Text("status") != "active" {
			continue
		}
		if trigger, _ := one.Fields["trigger"].(map[string]any); trigger["kind"] == "newsletter" {
			open, err := unfinished(ctx, db, one.ID)
			if err != nil {
				return err
			}
			if !open {
				continue // it was sent
			}
			thing.Kind, thing.Says = "newsletter", "These newsletters go out to the end, as the organization."
		}
		add(one.Person("ownerUserId"), thing)
	}
	return nil
}

// unfinished says whether somebody still waits for a newsletter.
func unfinished(ctx context.Context, db goeson.Reader, newsletter string) (open bool, err error) {
	err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM (SELECT DISTINCT ON (id) payload FROM "MemoryNodes" WHERE concept = 'v1:campaigns:journeyEnrollment'
			AND payload->>'journeyId' IN ($1, 'v1:campaigns:journey:' || $1) ORDER BY id, "createdAt" DESC) newest WHERE payload->>'status' IN ('active', 'waiting'))`, newsletter).Scan(&open)
	return open, err
}
