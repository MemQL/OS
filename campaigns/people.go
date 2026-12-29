package campaigns

// people.go -- campaignPeople: the people of one audience and where each
// stands, a page at a time, or counted. The list is read as the caller, who
// sees what the campaigns read already shows them; the opt-outs, which only
// the instance reads, are asked about the addresses that read answered and no
// others. Where places decide the list takes a permission of its own, and the
// count, which names nobody, does not. No line is logged: every one would be
// about a person.

import (
	"context"
	"slices"
	"strings"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// Where a person of a list stands. Only the confirmed get a newsletter.
const (
	standsConfirmed   = "confirmed"   // subscribed, and confirmed the address
	standsUnconfirmed = "unconfirmed" // subscribed to a list that asked for no confirmation
	standsPending     = "pending"     // was asked to confirm and has not yet
	standsBlocked     = "blocked"     // subscribed or pending here, and on an opt-out list
)

// allStands is every state a person may stand in; the rest are the
// subscription's own.
var allStands = []string{standsConfirmed, standsUnconfirmed, standsPending, "unsubscribed", "bounced", "complained", standsBlocked}

// stands is where r stands, given the reasons the page's addresses are blocked
// for. A person who left says so before any opt-out does: it is their own
// word. why is the opt-out's reason, for the blocked.
func (r Recipient) stands(blocked map[string]string) (state, why string) {
	switch r.SubscriptionStatus {
	case "", "subscribed", "pending":
	default:
		return r.SubscriptionStatus, ""
	}
	switch reason := blocked[EmailDigest(r.Email)]; {
	case reason != "":
		return standsBlocked, reason
	case r.SubscriptionStatus == "pending":
		return standsPending, ""
	case r.ConfirmedAt.IsZero():
		return standsUnconfirmed, ""
	}
	return standsConfirmed, ""
}

// suppressedAmong is SuppressionForSend for many people at once: the reason
// each address that may not be mailed from a list is blocked for, by its
// digest. The list every organization shares comes first, then the
// organization's own; a lifted opt-out blocks nothing. A read that fails is an
// error, never "nobody is blocked".
func (w *Worker) suppressedAmong(ctx context.Context, account string, people []Recipient) (map[string]string, error) {
	instance, err := asInstance(ctx, "suppression")
	if err != nil {
		return nil, err
	}
	shared, own, digestOf := map[string]string{}, map[string]string{}, map[string]string{}
	for part := range slices.Chunk(people, 250) {
		var ids []string
		for _, person := range part {
			digest := EmailDigest(person.Email)
			id := organizationSuppressionID(account, digest)
			ids, digestOf[id] = append(ids, digest, id), digest
		}
		if err := w.scanPages(instance, "suppressionsByIds", map[string]any{"suppressionIds": ids}, 0, func(row map[string]any) error {
			id, reason := bare(str(row, "id")), str(row, "reason")
			if digest := digestOf[id]; digest == "" {
				shared[id] = reason
			} else if str(row, "liftedAt") == "" {
				own[digest] = reason
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	for digest, reason := range shared {
		own[digest] = reason
	}
	return own, nil
}

// handlePeople is campaignPeople.
func (w *Worker) handlePeople(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	reply, err := w.people(memql.ContextWithFreshRead(ctx), argString(args, "audienceId"), argString(args, "stands"), argString(args, "after"), args["countOnly"] == true)
	return commandReply("campaignPeople", reply, err)
}

func (w *Worker) people(ctx context.Context, audienceID, stands, after string, countOnly bool) (map[string]any, error) {
	if stands != "" && !slices.Contains(allStands, stands) {
		return nil, refusal("People stand " + strings.Join(allStands, ", ") + ".")
	}
	audience, found, err := w.store.AudienceByID(ctx, audienceID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, refusal("There is no audience " + bare(audienceID) + ".")
	}
	if sees, err := w.seesPeople(ctx, audience.AccountID); err != nil {
		return nil, err
	} else if !sees {
		if !countOnly {
			return nil, discovery.NotPermitted("campaigns/people")
		}
		// Where to count from would say who comes next.
		if after != "" {
			return nil, refusal("A count is of the whole list.")
		}
		if err := w.requireRead(ctx, audience.AccountID); err != nil {
			return nil, err
		}
		if ctx, err = asInstanceByPlace(ctx, "people"); err != nil {
			return nil, err
		}
	}
	reply := map[string]any{"audienceId": audience.ID, "name": audience.Name}
	total, counts, people := 0, map[string]int{}, []map[string]any{}
	for _, state := range allStands {
		counts[state] = 0
	}
	// An answer is one page of the list. A page with nobody who stands as asked
	// is passed over, so an empty answer is the end of it.
	next := after
	for seen := map[string]bool{}; ; {
		page, following, err := w.store.RosterPage(ctx, audience.ID, next)
		if err != nil {
			return nil, err
		}
		blocked, err := w.suppressedAmong(ctx, audience.AccountID, page)
		if err != nil {
			return nil, err
		}
		for _, person := range page {
			state, why := person.stands(blocked)
			total, counts[state] = total+1, counts[state]+1
			if !countOnly && (stands == "" || stands == state) {
				people = append(people, map[string]any{
					"recipientId": person.ID, "email": person.Email, "displayName": person.DisplayName, "stands": state, "why": why,
					"source": person.Source, "joinedAt": timeText(person.JoinedAt), "confirmedAt": timeText(person.ConfirmedAt), "unsubscribedAt": timeText(person.UnsubscribedAt),
				})
			}
		}
		if next = following; next == "" || len(people) > 0 {
			break
		}
		if seen[next] {
			return nil, errScanRepeated
		}
		seen[next] = true
	}
	if countOnly {
		reply["total"], reply["counts"] = total, counts
		return reply, nil
	}
	reply["people"], reply["next"] = people, next
	return reply, nil
}

// timeText is a row's time as an answer gives it, "" when it has none.
func timeText(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}
