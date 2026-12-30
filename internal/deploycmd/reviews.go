package deploycmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// reviewSections names the server's section behind each state a listing takes.
var reviewSections = map[string]string{
	"waiting": "waitingReviews", "published": "publishedReviews", "declined": "declinedReviews", "removed": "removedReviews",
	"follow-up": "reviewFollowup", "next": "reviewWork", "all": "reviews",
}

// reviewDecisions names the server's operation behind each decision a person
// takes. Those in reasonedDecisions carry one of the listed reasons.
var reviewDecisions = map[string]string{
	"publish": "publishReview", "decline": "declineReview", "ask-to-fix": "askToFix", "concern": "escalate",
	"remove": "removeReview", "resolve": "resolveFollowup", "erase": "eraseReviewer",
}

var reasonedDecisions = []string{"decline", "ask-to-fix", "remove"}

// reviewFacts names what the server says about one review. Any other fact is a
// line of its history.
var reviewFacts = map[string]string{
	"Public display": "publicDisplay", "Verified buyer": "verifiedBuyer", "Open follow-up": "openFollowUp", "Status": "status",
	"Revision": "textRevision", "Product": "product", "Submitted": "submitted", "Display name": "author", "Rating": "rating",
	"Title": "title", "Review": "review", "Earlier decisions": "earlierDecisions", "Writer data": "writerData",
}

var (
	reviewID       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	reviewRevision = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reviewReason   = regexp.MustCompile(`^[a-z_]{1,40}$`)
)

// ReviewDecisions are the decisions review-decide takes: all of them but the
// erasure, which has a command of its own.
func ReviewDecisions() []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(reviewDecisions)), func(name string) bool { return name == "erase" })
}

// ReviewStates are the states a listing takes.
func ReviewStates() []string { return slices.Sorted(maps.Keys(reviewSections)) }

// reviewSite is the site a review command works on, with the organization it
// belongs to: what every review page and decision has to name.
type reviewSite struct {
	call    Call
	account string
	site    string
}

// openReviews names the site's organization. Where places decide, whoever may decide on reviews
// need not be shown the site, and there is one organization: its page is asked for in that then,
// and the instance refuses a site it does not have.
func openReviews(ctx context.Context, c Call, siteID string) (reviewSite, error) {
	id := bareIn(siteType, siteID)
	if id == "" {
		return reviewSite{}, errors.New("expected a site ID")
	}
	site, err := first(ctx, c, "query siteById", map[string]any{"siteId": siteType + id})
	if err != nil {
		return reviewSite{}, err
	}
	if site == nil {
		return reviewSite{c, primaryAccount, id}, nil
	}
	account := bareIn(accountType, col(site, "accountId"))
	if bareIn(siteType, col(site, "id")) != id || account == "" {
		return reviewSite{}, errors.New("the site read back is not the one named")
	}
	return reviewSite{c, account, id}, nil
}

// page reads one of the site's review sections, with what narrows it.
func (r reviewSite) page(ctx context.Context, section string, narrow map[string]string) (map[string]any, error) {
	args := map[string]any{"accountId": r.account, "siteId": r.site, "section": section}
	for key, value := range narrow {
		if value != "" {
			args[key] = value
		}
	}
	return single(ctx, r.call, "builtin deployableSection", args)
}

// apply asks for an operation of a page at the revision it was read at. The
// server reads the page again and refuses any other revision.
func (r reviewSite) apply(ctx context.Context, section, selection, operation, revision string, more map[string]any) (map[string]any, error) {
	args := map[string]any{"accountId": r.account, "siteId": r.site, "section": section, "operation": operation, "revision": revision}
	if selection != "" {
		args["selection"] = selection
	}
	maps.Copy(args, more)
	row, err := single(ctx, r.call, "builtin deployableChange", args)
	if err != nil {
		return nil, err
	}
	if row["applied"] != operation {
		return nil, errors.New("the instance answered for another change")
	}
	return row, nil
}

// Reviews lists a site's reviews in one state, a page at a time: what waits
// when no state is named. No text and no writer is listed.
func Reviews(ctx context.Context, c Call, siteID, state, search, after string) (map[string]any, error) {
	if state == "" {
		state = "waiting"
	}
	section, ok := reviewSections[state]
	if !ok {
		return nil, errors.New("expected a state: " + strings.Join(ReviewStates(), ", "))
	}
	return reviewList(ctx, c, siteID, section, "reviews", map[string]string{"searchKey": search, "after": after})
}

// ReviewLog lists the decisions taken on a site's reviews, the newest first,
// or shows one of them, with who took it, by the id the list gives it.
func ReviewLog(ctx context.Context, c Call, siteID, search, after, entry string) (map[string]any, error) {
	return reviewList(ctx, c, siteID, "reviewLog", "log", map[string]string{"searchKey": search, "after": after, "selection": entry})
}

func reviewList(ctx context.Context, c Call, siteID, section, name string, narrow map[string]string) (map[string]any, error) {
	r, err := openReviews(ctx, c, siteID)
	if err != nil {
		return nil, err
	}
	page, err := r.page(ctx, section, narrow)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"siteId": r.site, "facts": labelled(page["facts"], false), name: labelled(page["records"], true)}
	if next := col(page, "next"); next != "" {
		out["next"] = next
	}
	return out, nil
}

// labelled is a page's facts or rows, in the server's order.
func labelled(v any, ids bool) []map[string]any {
	out := []map[string]any{}
	for _, row := range records(v) {
		shown := map[string]any{"label": col(row, "label"), "note": col(row, "note")}
		if ids {
			shown["id"] = col(row, "id")
		}
		out = append(out, shown)
	}
	return out
}

// Review shows one review: its words as they were written, its history, the
// decisions this person may take on it now, and the revision a decision has to
// bring back.
func Review(ctx context.Context, c Call, siteID, id string) (map[string]any, error) {
	if !reviewID.MatchString(id) {
		return nil, errors.New("expected a review ID")
	}
	r, err := openReviews(ctx, c, siteID)
	if err != nil {
		return nil, err
	}
	page, err := r.page(ctx, "reviews", map[string]string{"selection": id})
	if err != nil {
		return nil, err
	}
	return r.shownReview(id, page), nil
}

func (r reviewSite) shownReview(id string, page map[string]any) map[string]any {
	out := map[string]any{"siteId": r.site, "id": id, "revision": col(page, "revision"), "decisions": openDecisions(page)}
	history := []map[string]any{}
	for _, fact := range labelled(page["facts"], false) {
		if name := reviewFacts[col(fact, "label")]; name != "" {
			out[name] = fact["note"]
		} else {
			history = append(history, fact)
		}
	}
	out["history"] = history
	return out
}

// openDecisions is what a review's page offers this person, by the names
// review-decide takes, each with the reasons it takes.
func openDecisions(page map[string]any) map[string]any {
	open := map[string]any{}
	for _, row := range records(page["records"]) {
		operation, reason, _ := strings.Cut(col(row, "id"), ".")
		for name, named := range reviewDecisions {
			if named != operation {
				continue
			}
			reasons, _ := open[name].([]string)
			if reasons == nil {
				reasons = []string{}
			}
			if reason != "" {
				reasons = append(reasons, reason)
			}
			open[name] = reasons
		}
	}
	return open
}

// ReviewDecide records one decision on a review at the revision the person
// read, and reports the review as the instance holds it once that is done. It
// reads the review first to say why a decision is refused: the server's own
// check, at the write, is what refuses one on words nobody read.
func ReviewDecide(ctx context.Context, c Call, siteID, id, revision, decision, reason string) (map[string]any, error) {
	operation, ok := reviewDecisions[decision]
	if !ok {
		return nil, errors.New("expected a decision: " + strings.Join(ReviewDecisions(), ", "))
	}
	if !reviewID.MatchString(id) {
		return nil, errors.New("expected a review ID")
	}
	if !reviewRevision.MatchString(revision) {
		return nil, errors.New("expected the revision the review was read at, as the review command prints it")
	}
	if reasoned := slices.Contains(reasonedDecisions, decision); reasoned && !reviewReason.MatchString(reason) {
		return nil, fmt.Errorf("%s needs one of the reasons the review command lists for it", decision)
	} else if !reasoned && reason != "" {
		return nil, fmt.Errorf("%s takes no reason", decision)
	}
	r, err := openReviews(ctx, c, siteID)
	if err != nil {
		return nil, err
	}
	at := map[string]string{"selection": id}
	page, err := r.page(ctx, "reviews", at)
	if err != nil {
		return nil, err
	}
	if col(page, "revision") != revision {
		return nil, errors.New("the review, or the store's review settings, changed since you read it; read it again before deciding")
	}
	open := openDecisions(page)
	if len(open) == 0 {
		return nil, errors.New("you can read this review but not decide on it")
	}
	if reasons, offered := open[decision].([]string); !offered || reason != "" && !slices.Contains(reasons, reason) {
		return nil, fmt.Errorf("that decision is not open to you on this review now; these are: %s", strings.Join(slices.Sorted(maps.Keys(open)), ", "))
	}
	if reason != "" {
		operation += "." + reason
	}
	if _, err := r.apply(ctx, "reviews", id, operation, revision, nil); err != nil {
		return nil, err
	}
	page, err = r.page(ctx, "reviews", at)
	if err != nil {
		return nil, fmt.Errorf("the decision is recorded, but the review could not be read back: %w", err)
	}
	held := r.shownReview(id, page)
	return map[string]any{"siteId": r.site, "id": id, "applied": decision, "status": held["status"], "publicDisplay": held["publicDisplay"]}, nil
}

// offers reports whether a page offers an operation to this person.
func offers(page map[string]any, operation string) bool {
	return slices.ContainsFunc(records(page["records"]), func(row map[string]any) bool { return col(row, "id") == operation })
}

// ReviewExport answers the store's whole review record as the server wrote it,
// one JSON document, and beside it what the document counts.
func ReviewExport(ctx context.Context, c Call, siteID string) (string, map[string]any, error) {
	r, err := openReviews(ctx, c, siteID)
	if err != nil {
		return "", nil, err
	}
	page, err := r.page(ctx, "reviewSettings", nil)
	if err != nil {
		return "", nil, err
	}
	if !offers(page, "exportReviews") {
		return "", nil, errors.New("the export is not open to you: it needs the instance's export switch, and the store's named approver or the Owner of the instance")
	}
	row, err := r.apply(ctx, "reviewSettings", "", "exportReviews", col(page, "revision"), nil)
	if err != nil {
		return "", nil, err
	}
	document := col(row, "document")
	var held struct {
		Format             string
		Reviews, Decisions []json.RawMessage
	}
	if json.Unmarshal([]byte(document), &held) != nil || held.Format != "memql.reviews.export/v1" {
		return "", nil, errors.New("the instance answered no review record")
	}
	return document, map[string]any{"siteId": r.site, "reviews": len(held.Reviews), "decisions": len(held.Decisions)}, nil
}

// personType is the canonical prefix of a person's id.
const personType = "v1:identity:user:"

// ReviewSettingsInput is at most one change to a store's review policy:
// whether its published reviews show, on or off, or the person who approves
// removals, by their id or "me" for the caller, or the invitations to buyers,
// off, or the days after the order with the template and the sender. None only
// reads it.
type ReviewSettingsInput struct{ Display, Approver, Invite, Template, Sender string }

// inviteEntry is the invitations a change turns on, as the instance takes them.
func (in ReviewSettingsInput) inviteEntry() (string, error) {
	if in.Invite == "" || in.Invite == "off" {
		if in.Template != "" || in.Sender != "" {
			return "", errors.New("a template and a sender go with the days after the order")
		}
		return "", nil
	}
	days, err := strconv.Atoi(in.Invite)
	template, sender := bareIn("v1:campaigns:template:", in.Template), bareIn("v1:campaigns:senderIdentity:", in.Sender)
	if err != nil || days < 1 || days > 56 || template == "" || sender == "" {
		return "", errors.New("expected 1 to 56 days after the order, a template's ID and a sender's ID")
	}
	return fmt.Sprintf("%d %s %s", days, template, sender), nil
}

// ReviewSettings makes that change, when it is one, and shows the store's
// policy and what its reviews are ready for, as the instance holds them then.
func ReviewSettings(ctx context.Context, c Call, siteID string, in ReviewSettingsInput) (map[string]any, error) {
	if in.Display != "" && in.Approver != "" || in.Invite != "" && in.Display+in.Approver != "" {
		return nil, errors.New("change the display, the approver or the invitations, one at a time")
	}
	entry, err := in.inviteEntry()
	if err != nil {
		return nil, err
	}
	person := in.Approver
	if person != "" && person != "me" {
		if person = bareIn(personType, person); person == "" {
			return nil, errors.New("expected a person's ID, or me")
		}
	}
	// Each change with the section that offers it. The display turns off from
	// the section it always has.
	section, operation := "reviewPolicy", ""
	switch {
	case in.Display == "on":
		operation = "showReviews"
	case in.Display == "off":
		section, operation = "reviewSettings", "hideReviews"
	case in.Display != "":
		return nil, errors.New("expected the display on or off")
	case person != "":
		operation = "setApprover"
	case entry != "":
		operation = "startInvitations"
	case in.Invite == "off":
		operation = "stopInvitations"
	}
	r, err := openReviews(ctx, c, siteID)
	if err != nil {
		return nil, err
	}
	if person == "me" {
		me, err := single(ctx, c, "query currentUser", nil)
		if err != nil {
			return nil, err
		}
		person = bareIn(personType, col(me, "id"))
	}
	var more map[string]any
	if entry += person; entry != "" {
		more = map[string]any{"entry": entry}
	}
	if operation != "" {
		page, err := r.page(ctx, section, nil)
		if err != nil {
			return nil, err
		}
		// A display that is as asked needs no change, and is offered none.
		if in.Display == "" || in.Display != displayOf(page) {
			if !offers(page, operation) {
				return nil, errors.New("that change is not open to you: the store's named approver shows and hides the reviews (the Owner of the instance can hide them too), and that person or the organization's owner names the approver. The approver also starts and stops the invitations, which one website of a store sends. Both need the reviews and publish parts, and the instance's changes turned on")
			}
			if _, err := r.apply(ctx, section, "", operation, col(page, "revision"), more); err != nil {
				if operation == "setApprover" {
					return nil, fmt.Errorf("the approver was not named. They have to be a member of the organization with the reviews and publish parts, and nobody who runs the instance: %w", err)
				}
				if operation == "startInvitations" {
					return nil, fmt.Errorf("the invitations were not turned on. They need an active sender and a published marketing template of this organization, whose text and HTML both carry {{fields.productHandle}} and {{fields.reviewToken}}, the email connection, and the host the organization's email links open on (email-links): %w", err)
				}
				return nil, err
			}
		}
	}
	policy, err := r.page(ctx, "reviewPolicy", nil)
	if err != nil {
		return nil, err
	}
	readiness, err := r.page(ctx, "reviewSettings", nil)
	if err != nil {
		return nil, err
	}
	return map[string]any{"siteId": r.site, "policy": labelled(policy["facts"], false), "readiness": labelled(readiness["facts"], false)}, nil
}

// displayOf is a page's public display as review-settings takes it, or "" for
// a page that does not say.
func displayOf(page map[string]any) string {
	for _, fact := range labelled(page["facts"], false) {
		if fact["label"] == "Public display" {
			return map[any]string{"Off": "off", "Enabled for published reviews": "on"}[fact["note"]]
		}
	}
	return ""
}
