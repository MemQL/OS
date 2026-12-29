package campaigns

// count.go -- campaignCount: how many people a list has, runs an automation and
// messages an email, and how often a newsletter was opened. Where places decide, whoever sees newsletters is told how many
// there are and not who they are, so the instance counts, of what the caller is
// shown themself.

import (
	"context"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// counts are what is counted, each with the query that does and what it is asked by.
var counts = map[string]struct {
	query string
	by    []string
}{
	"people":      {"audienceRosterSize", []string{"audienceId"}},
	"subscribers": {"audienceSubscriberCount", []string{"audienceId"}},
	"runs":        {"journeyEnrollmentCounts", []string{"journeyId", "status", "stepId", "exitReason"}},
	"messages":    {"deliveryCounts", []string{"templateId", "journeyId", "status", "providerStatus"}},
	"engagement":  {"newsletterEngagementCounts", []string{"journeyId", "kind"}},
}

const countNeedsOne = "Count the people or subscribers of an audience, the runs of an automation, the messages of an email or a newsletter, or the opened or clicked of a newsletter."

// handleCount is campaignCount.
func (w *Worker) handleCount(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	reply, err := w.counted(memql.ContextWithFreshRead(ctx), args)
	return commandReply("campaignCount", reply, err)
}

func (w *Worker) counted(ctx context.Context, args map[string]any) (map[string]any, error) {
	of, known := counts[argString(args, "of")]
	if !known {
		return nil, refusal(countNeedsOne)
	}
	asked, named := map[string]any{}, 0
	for _, key := range of.by {
		value := argString(args, key)
		if value == "" {
			continue
		}
		asked[key] = value
		var account string
		var found bool
		var err error
		switch key {
		case "audienceId":
			var row Audience
			row, found, err = w.store.AudienceByID(ctx, value)
			account = row.AccountID
		case "templateId":
			var row Template
			row, found, err = w.store.TemplateByID(ctx, value)
			account = row.AccountID
		case "journeyId":
			var row map[string]any
			row, err = w.journeyByID(ctx, value)
			account, found = str(row, "accountId"), row != nil
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, refusal(countNeedsOne)
		}
		if err := w.requireRead(ctx, account); err != nil {
			return nil, err
		}
		asked[key], named = bare(value), named+1
	}
	if named == 0 || argString(args, "of") == "engagement" && asked["kind"] == nil {
		return nil, refusal(countNeedsOne)
	}
	instance, err := asInstanceByPlace(ctx, "counts")
	if err != nil {
		return nil, err
	}
	n, atLeast, err := w.store.count(instance, of.query, asked)
	return map[string]any{"count": n, "atLeast": atLeast}, err
}
