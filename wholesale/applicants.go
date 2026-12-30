package wholesale

// applicants.go -- the emails to a store's applicants and buyers: the terms to
// accept, and what became of the application. Their words are the organization's
// own templates, chosen by the merchant or an operator. The schedule's pass sends
// them, one at most a pass, as notices.go tells a store's team, and with the same
// care: the email app's receipt under one name for each email decides whether it
// may go again.
//
// An applicant's address is whatever somebody typed into an open form, so what
// goes to it says little: no template can show what else the form holds, and what
// was typed and looks like a web address is left out. The terms' link reaches
// whoever reads that mailbox, and nobody else, so an acceptance through it is the
// app's one proof that the applicant does.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/email"
	"github.com/MemQL/OS/wholesale/decisions"
	"github.com/MemQL/OS/wholesale/program"
)

const (
	emailsConcept         = "v1:wholesale:wholesaleEmails"
	applicantEmailConcept = "v1:wholesale:applicantEmail"
	// applicantsActor is the system actor of the pass and of the reads and the
	// one write behind an applicant's link. It sees every store.
	applicantsActor = "system:wholesale:applicants"
	// applicantEmailWindow is how far back the pass looks for what an applicant
	// was not written about. It is long enough for any outage.
	applicantEmailWindow = 30 * 24 * time.Hour
	// DefaultStatement is what an applicant accepts unless the store words it.
	DefaultStatement = "I have read and accept the Wholesale Terms and Conditions and the MAP Policy shown above."

	// EmailsWrittenLine is the line every change of what applicants are written
	// with leaves: the store, who made it and which emails go out.
	EmailsWrittenLine = "wholesale: what a store's applicants are written with was written"
	// ApplicantNotToldLine is the line for a person: an email to an applicant did
	// not go, and no later pass changes that by itself, or none has in a day.
	ApplicantNotToldLine = "wholesale: an email to an applicant did not go"
	// ApplicantsWaitLine is the line of emails that could not be read or written.
	ApplicantsWaitLine = "wholesale: emails to applicants wait for the next pass"
)

// The emails, by what an application stands at.
const (
	mailTerms    = "terms"
	mailApproved = "approved"
	mailRejected = "rejected"
	mailRevoked  = "revoked"
)

var applicantMails = []string{mailTerms, mailApproved, mailRejected, mailRevoked}

// applicantFields are what a template may show of an application, as
// {{fields.NAME}}: every email's, then the terms' own and the approval's own.
func applicantFields(kind string) []string {
	names := []string{"companyName", "applicantName", "signInEmail", "storeName"}
	switch kind {
	case mailTerms:
		names = append(names, "termsUrl", "termsExpiresOn")
	case mailApproved:
		names = append(names, "priceSheetUrl")
	}
	return names
}

// linkField is the field that holds an email's private link, or "".
func linkField(kind string) string {
	return map[string]string{mailTerms: "termsUrl", mailApproved: "priceSheetUrl"}[kind]
}

// owed is the email an application stands for now, or "". Nobody hears of an
// approval or a removal before it was verified in the store, nor is sent terms
// that nothing waits for: a store that asks for a signed copy gets one its own
// way, since a click is none.
func owed(v program.Review) string {
	switch {
	case v.Access.Queue != "" || v.Access.Decision != v.Decision:
	case v.Decision == "Submitted" && v.Rule.Action == "requireTerms" && v.Waiting():
		return mailTerms
	case v.Decision == "Approved" && v.Price.ID != "":
		return mailApproved
	case v.Decision == "Rejected":
		return mailRejected
	case v.Decision == "Revoked":
		return mailRevoked
	}
	return ""
}

// written reports whether a person of the store recorded that they wrote to the
// applicant about where the application stands now, or that nobody is to.
func written(v program.Review) bool {
	return v.Contact.Basis == v.Basis("recordFollowUp") && (v.Contact.Action == "recordFollowUp" || v.Contact.Action == "suppressNotice")
}

// storeEmails is what a store's applicants are written with.
type storeEmails struct {
	account, site, store, sender, statement string
	templates                               map[string]string    // by email, for those that go
	since                                   map[string]time.Time // from when on each goes by itself
	version                                 time.Time
}

func storeEmailsOf(row map[string]any) storeEmails {
	e := storeEmails{account: accountRef(trimmed(row["accountId"])), site: bareID(trimmed(row["siteId"])), store: bareID(trimmed(row["storeId"])),
		sender: bareID(trimmed(row["senderId"])), statement: cmp.Or(trimmed(row["statement"]), DefaultStatement),
		templates: map[string]string{}, since: map[string]time.Time{}, version: rowTime(row["createdAt"])}
	list, _ := row["emails"].([]any)
	for _, item := range list {
		one, _ := item.(map[string]any)
		kind, template := trimmed(one["kind"]), bareID(trimmed(one["templateId"]))
		if slices.Contains(applicantMails, kind) && template != "" {
			e.templates[kind], e.since[kind] = template, rowTime(one["since"])
		}
	}
	return e
}

// refusal is a sentence for the merchant or the operator who made a call, on what
// they can put right. It holds nothing of an applicant's.
type refusal string

func (r refusal) Error() string { return "wholesale: " + string(r) }

func refused(format string, args ...any) error { return refusal(fmt.Sprintf(format, args...)) }

// answered is a step's receipt. A refusal is in it, as an email automation's
// issues are, since the text of an error never reaches the caller.
func answered(kind string, fields map[string]any, err error) ([]memorynodes.MemoryNode, error) {
	var says refusal
	if errors.As(err, &says) {
		return receipt(kind, map[string]any{"saved": false, "issues": []string{string(says)}})
	}
	if err != nil {
		return nil, err
	}
	fields["saved"], fields["issues"] = true, []string{}
	return receipt(kind, fields)
}

func (p *Provider) setEmails(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	chosen, err := p.chooseEmails(ctx, args)
	return answered("wholesale:emails:written", chosen, err)
}

// chooseEmails chooses what a store's applicants are written with: whole, so what
// a call leaves out is cleared.
func (p *Provider) chooseEmails(ctx context.Context, args map[string]any) (map[string]any, error) {
	if err := discovery.NotThere("wholesale"); err != nil {
		return nil, err
	}
	where := map[string]any{"accountId": accountRef(trimmed(args["accountId"])), "siteId": bareID(trimmed(args["siteId"])), "storeId": bareID(trimmed(args["storeId"]))}
	store, site := where["storeId"].(string), where["siteId"].(string)
	by, writer := "", ctx
	var review *programReview
	setsUp := false
	if err := discovery.Reads(ctx, func(ctx context.Context) error {
		setsUp = p.setsStoresUp(ctx, where["accountId"].(string))
		return nil
	}); err != nil {
		return nil, err
	}
	if setsUp {
		found, err := p.reviewOf(memql.ContextWithFreshRead(checks(ctx)), where["accountId"].(string), site, store, nil)
		if err != nil {
			return nil, err
		}
		review, by = found, callerOf(ctx)
	} else {
		merchant, err := p.merchantOf(ctx, where, false)
		if err != nil {
			return nil, err
		}
		review, by, writer = merchant.programReview, merchant.actor, merchant.ctx
	}

	want := storeEmails{account: review.Account, sender: bareID(trimmed(args["senderId"])), statement: cmp.Or(trimmed(args["statement"]), DefaultStatement)}
	if !program.ValidStatement(want.statement) {
		return nil, refused("the statement is one line of up to 1000 bytes")
	}
	existing, err := p.one(checks(ctx), "wholesaleEmailsById", map[string]any{"emailsId": store})
	if err != nil {
		return nil, err
	}
	held, going, emails := storeEmailsOf(existing), []string{}, []any{}
	// A caller that changes part of what it read sends the whole back, and names
	// the version it read ("none" where there was none): another's change since
	// would be undone.
	if read := trimmed(args["readAt"]); read != "" && !rowTime(read).Equal(held.version) {
		return nil, refusal(ChangedWhileEditingSentence)
	}
	for _, kind := range applicantMails {
		template := bareID(trimmed(args[kind+"TemplateId"]))
		if template == "" {
			continue
		}
		_, fault, err := p.applicantTemplate(checks(ctx), want.account, kind, template)
		if err != nil {
			return nil, err
		}
		if fault != "" {
			return nil, refused("the template for the %s email cannot be sent: %s", kind, fault)
		}
		// One that already went goes on from where it began: a new template alone
		// brings nobody an email about the past, nor loses one that is due.
		since := held.since[kind]
		if since.IsZero() || held.sender == "" {
			since = p.clock()
		}
		going, emails = append(going, kind), append(emails, map[string]any{"kind": kind, "templateId": template, "since": stamp(since)})
	}
	if (want.sender == "") != (len(emails) == 0) {
		return nil, refused("name a sender and at least one template together, or neither to write to nobody")
	}
	if want.sender != "" {
		if _, active, err := p.noticeSender(checks(ctx), want.account, want.sender); err != nil {
			return nil, err
		} else if !active {
			return nil, refused("%q is no active sender of the store's organization", want.sender)
		}
	}
	// The call states no one right, as either of two is enough. So where places decide nothing
	// lends its caller the right to write: the permission was asked for above, and the instance writes.
	if !discovery.NeedsDataRight() {
		if writer, err = discovery.InstanceFor(writer, "system:wholesale:emails"); err != nil {
			return nil, err
		}
	}
	err = p.write(memql.ContextWithRowVersionFence(writer, emailsConcept, store, held.version), "setWholesaleEmailsRow", emailsConcept, store, map[string]any{
		"emailsId": store, "ownerUserId": review.Owner, "storeId": store, "siteId": site, "accountId": review.Account,
		"senderId": want.sender, "statement": want.statement, "emails": emails,
	})
	if memql.IsRowVersionChanged(err) {
		return nil, refusal(ChangedWhileEditingSentence)
	}
	if err != nil {
		return nil, err
	}
	p.log().Info(EmailsWrittenLine, "component", "wholesale", "storeId", store, "by", by, "emails", going)
	return map[string]any{"storeId": store, "emails": going}, nil
}

// setsStoresUp says whether the caller sets up the stores of an account: trusted server code,
// one of the cluster's operators or, where places decide, whoever may set wholesale up there.
// The review that follows holds the site and the store to that account. mayConfigureStores
// doesn't answer this: where places decide it admits everybody.
func (p *Provider) setsStoresUp(ctx context.Context, account string) bool {
	return auth.OriginFromContext(ctx).IsInternal() || discovery.ByPlace(func() bool { return isClusterOperator(ctx) }, func() bool {
		return p.permitted(ctx, account, "set-up")
	})
}

// applicantTemplate is the organization's template for one email, and what keeps
// it from being sent as it is, or "".
func (p *Provider) applicantTemplate(ctx context.Context, account, kind, id string) (campaigns.Template, string, error) {
	template, found, err := campaigns.NewStore(p.engine).TemplateByID(ctx, id)
	if err != nil {
		return template, "", err
	}
	if !found || id == "" || bareID(template.AccountID) != bareID(account) {
		return template, "it is no template of the store's organization", nil
	}
	sample := map[string]string{}
	for _, name := range applicantFields(kind) {
		sample[name] = name
	}
	if _, err := template.RequestEmail(sample, linkField(kind)); err != nil {
		return template, err.Error(), nil
	}
	// What the applicant typed may be left out (composeMail), and no email goes
	// without a subject.
	sample["companyName"], sample["applicantName"] = "", ""
	if msg, err := template.RequestEmail(sample, linkField(kind)); err == nil && strings.TrimSpace(msg.Subject) == "" {
		return template, "its subject is empty when an applicant's name and company are left out", nil
	}
	return template, "", nil
}

// applicantMail is one email to an applicant as its row holds it: a notice, which
// email it is, how many times it was asked for, and who had it sent.
type applicantMail struct {
	notice
	kind, by string
	attempt  int
	// opens is the last attempt Azure took: the links of the ones before it no
	// longer open. 0 while none was taken.
	opens int
}

func mailID(application, kind string) string { return application + "-" + kind }

// newMail is an email that has no row yet, due since a time.
func newMail(v program.Scope, application, kind string, due time.Time) applicantMail {
	m := applicantMail{kind: kind, attempt: 1, notice: notice{application: application, owner: v.Owner, account: v.Account, site: v.Site, store: v.Store, applied: due}}
	return m.named()
}

func mailOf(row map[string]any) applicantMail {
	m := applicantMail{notice: noticeOf(row), kind: trimmed(row["kind"]), by: trimmed(row["requestedBy"]), attempt: whole(row["attempt"]), opens: whole(row["linkAttempt"])}
	m.applied = rowTime(row["dueAt"])
	// A write keeps what it leaves out, so the row of an email sent again still
	// holds when the one before went.
	if m.opens < m.attempt {
		m.sent = time.Time{}
	}
	return m.named()
}

// named is the email under the name the email app knows this attempt by.
func (m applicantMail) named() applicantMail {
	m.intent = fmt.Sprintf("wholesale-applicant:%s:%s:%d", m.kind, m.application, m.attempt)
	return m
}

// whole is a row's whole number, however it was decoded.
func whole(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

func (p *Provider) sendEmail(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	asked, err := p.askForEmail(ctx, args)
	return answered("wholesale:email:asked", asked, err)
}

// askForEmail has the email an application stands for sent, or sent again, by a
// merchant of the store. The next pass sends it.
func (p *Provider) askForEmail(ctx context.Context, args map[string]any) (map[string]any, error) {
	v, err := p.merchantOf(ctx, map[string]any{"applicationId": args["applicationId"]}, true)
	if err != nil {
		return nil, err
	}
	kind := owed(v.Review)
	if kind == "" {
		return nil, refused("no email stands for this application now: an approval or a removal is told once it was verified in the store (and an approval once a price sheet is saved), and terms are sent while the store asks for them and they are not accepted")
	}
	row, err := p.one(checks(ctx), "wholesaleEmailsById", map[string]any{"emailsId": v.Store})
	if err != nil {
		return nil, err
	}
	if conf := storeEmailsOf(row); conf.sender == "" || conf.templates[kind] == "" {
		return nil, refused("no template is chosen for the %s email", kind)
	}
	id := mailID(v.Application, kind)
	rows, err := p.allRows(checks(ctx), "applicantEmailsByIds", map[string]any{"emailIds": []string{applicantEmailConcept + ":" + id}})
	if err != nil {
		return nil, err
	}
	now := p.clock()
	was := newMail(v.Scope, v.Application, kind, now)
	next := was
	if len(rows) > 0 {
		was = mailOf(rows[0])
		switch was.status {
		case noticeHeld:
			return nil, refused("the %s email already waits to go out", kind)
		case noticeUnknown:
			return nil, refused("nobody knows yet whether the last %s email went; it is settled within a day", kind)
		}
		next.attempt = was.attempt + 1
	}
	next = next.again(v.actor, now)
	if err := p.recordMail(v.ctx, was, next.named()); memql.IsRowVersionChanged(err) {
		return nil, refused("the %s email changed meanwhile; look at the application again", kind)
	} else if err != nil {
		return nil, err
	}
	return map[string]any{"applicationId": v.Application, "email": kind, "attempt": next.attempt}, nil
}

// again is an email a person has asked for, waiting for its turn. It is a new
// hand-over: what Azure did with the one before says nothing of it (taken).
func (m applicantMail) again(by string, now time.Time) applicantMail {
	m.by, m.next, m.sent = by, now, time.Time{}
	m.notice = m.is(noticeHeld, heldAsked, now)
	return m
}

// mailApplicants runs one pass, for the schedule alone: it settles what became of
// the emails that went, and then sends one at most.
func (p *Provider) mailApplicants(ctx context.Context, _ map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	pass, end, err := p.scheduled(ctx, applicantsActor)
	if err != nil {
		return nil, err
	}
	defer end()
	if p.siteHost == nil {
		return nil, errors.New("wholesale: the node cannot say where a site's links open")
	}
	unsettled := p.settleMails(pass)
	var sent, failed int
	// Without this app in the instance no applicant or buyer is written to any more.
	if auth.AppNow("wholesale") != auth.AppOff {
		if sent, failed, err = p.mailOne(pass); err != nil {
			return nil, err
		}
	}
	return receipt("wholesale:applicants:mailed", map[string]any{"sent": sent, "failed": unsettled + failed})
}

// settleMails is settleNotices for the emails to applicants.
func (p *Provider) settleMails(ctx context.Context) (failed int) {
	due, _, err := p.rows(memql.ContextWithCursor(ctx, ""), "applicantEmailsDue", map[string]any{"dueBefore": stamp(p.clock())})
	if err != nil {
		failed = 1
	}
	for _, row := range due {
		if ctx.Err() != nil {
			return failed
		}
		was := mailOf(row)
		now := was
		var missed error
		if now.notice, missed = p.settled(ctx, was.notice); missed == nil {
			missed = p.recordMail(ctx, was, now)
		}
		if missed != nil && !memql.IsRowVersionChanged(missed) {
			failed++
			err = cmp.Or(err, missed)
		}
	}
	if err != nil {
		p.log().Warn(ApplicantsWaitLine, "component", "wholesale", "emails", failed, "error", err)
	}
	return failed
}

// mailOne sends one email at most. Chance says which store is first, so a crowd at
// one of them takes no more than its share, and one whose own template, sender or
// site is at fault leaves its turn to the next.
func (p *Provider) mailOne(ctx context.Context) (sent, failed int, err error) {
	rows, err := p.allRows(ctx, "applicantEmailsHeld", nil)
	if err != nil {
		return 0, 0, err
	}
	held := map[string][]applicantMail{} // by store, the longest due first
	for _, row := range rows {
		m := mailOf(row)
		if m.next.After(p.clock()) {
			if m.reason == heldBusy {
				return 0, 0, nil // Azure asked for a wait, and that is every store's
			}
			continue
		}
		held[m.store] = append(held[m.store], m)
	}
	stores, err := p.allRows(ctx, "wholesaleEmailsOfAllStores", nil)
	if err != nil {
		return 0, 0, err
	}
	rand.Shuffle(len(stores), func(i, j int) { stores[i], stores[j] = stores[j], stores[i] })
	for _, row := range stores {
		conf := storeEmailsOf(row)
		if conf.sender == "" {
			continue
		}
		told, missed, err := p.mailStore(ctx, conf, held[conf.store])
		failed += missed
		if told.status == noticeSent {
			sent++
		}
		if ctx.Err() != nil {
			return sent, failed, ctx.Err()
		}
		if err != nil {
			failed++
			p.log().Warn(ApplicantsWaitLine, "component", "wholesale", "storeId", conf.store, "error", err)
		}
		if told.endsThePass() {
			break
		}
	}
	return sent, failed, nil
}

// mailStore comes to a store's emails, those that wait before those that are new,
// until one is out, Azure refuses the store's, or something holds back every store. It looks at a page of them
// at most.
func (p *Provider) mailStore(ctx context.Context, conf storeEmails, held []applicantMail) (told notice, failed int, err error) {
	// The store's program may have moved to another website of its owner since
	// the emails were chosen: the settings say where it is now.
	settings, err := p.settingsRowAt(ctx, conf.store)
	if err != nil {
		return told, 0, err
	}
	conf.site = cmp.Or(bareID(trimmed(settings["siteId"])), conf.site)
	looked := 0
	each := func(was applicantMail) (more bool, err error) {
		if looked++; looked > noticePage {
			return false, nil
		}
		now, err := p.mailApplicant(ctx, conf, was)
		told = now.notice
		if err != nil {
			failed++
			p.log().Warn(ApplicantsWaitLine, "component", "wholesale", "storeId", conf.store, "applicationId", was.application, "error", err)
		}
		// A refusal that was not this address's is the store's: the next one
		// would be refused alike, and repeating it risks a lockout.
		refused := told.status == noticeHeld && told.reason == heldRefused
		return !told.endsThePass() && !refused, ctx.Err()
	}
	for _, was := range held {
		if more, err := each(was); err != nil || !more {
			return told, failed, err
		}
	}
	return told, failed, p.newlyOwed(ctx, conf, each)
}

// newlyOwed hands on the emails of a store that have become due and have no row
// yet, the oldest first, for as long as each answers that the next is wanted.
// They are looked for among what arrived or was decided in the window, since each
// email was chosen.
func (p *Provider) newlyOwed(ctx context.Context, conf storeEmails, each func(applicantMail) (bool, error)) error {
	store, err := p.reviewOf(ctx, conf.account, conf.site, conf.store, nil)
	if err != nil {
		return err
	}
	from := p.clock()
	for _, since := range conf.since {
		if since.Before(from) {
			from = since
		}
	}
	if oldest := p.clock().Add(-applicantEmailWindow); from.Before(oldest) {
		from = oldest
	}
	args := map[string]any{"storeId": conf.store, "since": stamp(from)}
	arrived, decided := map[string]time.Time{}, map[string]time.Time{}
	var ids []string
	if store.Rule.Action == "requireTerms" { // otherwise no one who has only applied is due anything
		apps, err := p.allRows(ctx, "applicationsToAnnounce", args)
		if err != nil {
			return err
		}
		for _, app := range apps {
			if id := bareID(trimmed(app["id"])); bareID(trimmed(app["siteId"])) == conf.site {
				ids, arrived[id] = append(ids, id), rowTime(app["submittedAt"])
			}
		}
	}
	events, err := p.allRows(ctx, "applicationDecisionsSince", args)
	if err != nil {
		return err
	}
	for _, e := range events {
		id := bareID(trimmed(e["applicationId"]))
		if bareID(trimmed(e["siteId"])) != conf.site {
			continue // it came through a site the store's program was tied to before
		}
		if _, listed := arrived[id]; !listed && decided[id].IsZero() {
			ids = append(ids, id)
		}
		decided[id] = rowTime(e["decidedAt"])
	}
	for batch := range slices.Chunk(ids, noticePage) {
		states, err := decisions.Page(batch, conf.site, conf.store, conf.account, func(keys []string) ([]map[string]any, error) {
			return p.allRows(ctx, "applicationDecisionsByIds", map[string]any{"decisionIds": keys})
		})
		if err != nil {
			return err
		}
		var due []applicantMail
		var names []string
		for _, id := range batch {
			state := store.Review
			state.Application, state.Decision, state.Access = id, states[id].Decision, states[id]
			kind, at := owed(state), decided[id]
			if kind == mailTerms {
				at = arrived[id]
			}
			if kind == "" || conf.templates[kind] == "" || at.Before(conf.since[kind]) {
				continue
			}
			due, names = append(due, newMail(store.Scope, id, kind, at)), append(names, applicantEmailConcept+":"+mailID(id, kind))
		}
		if len(due) == 0 {
			continue
		}
		rows, err := p.allRows(ctx, "applicantEmailsByIds", map[string]any{"emailIds": names})
		if err != nil {
			return err
		}
		has := map[string]bool{}
		for _, row := range rows {
			has[bareID(trimmed(row["id"]))] = true
		}
		for _, m := range due {
			if has[mailID(m.application, m.kind)] {
				continue
			}
			if more, err := each(m); err != nil || !more {
				return err
			}
		}
	}
	return nil
}

// mailApplicant comes to one email whose time it is, judges it again and hands it
// over, and records what it is then.
func (p *Provider) mailApplicant(ctx context.Context, conf storeEmails, was applicantMail) (applicantMail, error) {
	now := was
	msg, as, err := p.composeMail(ctx, conf, &now)
	if err != nil {
		// Nothing was handed over, so what the row held says nothing of Azure.
		return applicantMail{}, err
	}
	if now.notice == was.notice {
		var said error
		if now.notice, said = p.deliver(ctx, was.notice, msg, as); refusedAddress(said) {
			// Trying again would be refused again: it ends, for a person to see.
			now.notice = now.is(noticeUndelivered, heldRefused, p.clock())
			now.next = time.Time{}
		}
	}
	if err = p.recordMail(ctx, was, now); memql.IsRowVersionChanged(err) {
		err = nil // another pass came to it too, and its row stands
	}
	return now, err
}

// refusedAddress reports whether a hand-over was refused for good for what this
// one email is: its recipient, or a request Azure cannot take. A refusal of the
// key or the sender (401, 403) or of the service's own set-up is not.
func refusedAddress(err error) bool {
	var se *email.SendError
	return errors.As(err, &se) && se.Permanent && se.NotAccepted && (se.StatusCode == http.StatusBadRequest || errors.Is(err, email.ErrRecipient))
}

// composeMail makes one email as it goes now, with a private link of its own. One
// that is not to go leaves m with what it is instead.
func (p *Provider) composeMail(ctx context.Context, conf storeEmails, m *applicantMail) (msg email.Message, as email.SendAs, err error) {
	hold := func(reason string) (email.Message, email.SendAs, error) {
		m.notice = p.heldBack(m.notice, reason, 0)
		return msg, as, nil
	}
	app, err := p.one(ctx, "applicationById", map[string]any{"applicationId": m.application})
	if err != nil {
		return msg, as, err
	}
	// One of a site the store's program was tied to before is not this program's
	// to write about, as newlyOwed has it.
	if app != nil && bareID(trimmed(app["siteId"])) != conf.site {
		app = nil
	}
	if app != nil {
		v, err := p.reviewOf(ctx, conf.account, conf.site, conf.store, app)
		if err != nil {
			return msg, as, err
		}
		if owed(v.Review) != m.kind || m.by == "" && written(v.Review) {
			app = nil
		}
	}
	if app == nil {
		m.notice = m.is(noticeNotNeeded, "", p.clock())
		m.next = time.Time{}
		return msg, as, nil
	}
	mailbox := trimmed(app["applicantEmail"])
	if _, blocked, err := campaigns.NewStore(p.engine).BlockingSuppression(ctx, bareID(conf.account), campaigns.EmailDigest(mailbox)); err != nil {
		return msg, as, err
	} else if blocked {
		m.notice = m.is(noticeSuppressed, "", p.clock())
		m.next = time.Time{}
		return msg, as, nil
	}
	as, active, err := p.noticeSender(ctx, conf.account, conf.sender)
	if err != nil {
		return msg, as, err
	}
	if !active {
		return hold(heldSender)
	}
	template, fault, err := p.applicantTemplate(ctx, conf.account, m.kind, conf.templates[m.kind])
	if err != nil {
		return msg, as, err
	}
	if fault != "" {
		return hold(heldTemplate)
	}
	name, err := campaigns.NewStore(p.engine).AccountName(ctx, conf.account)
	if err != nil {
		return msg, as, err
	}
	// Whoever filled in the form may have typed somebody else's address, and a
	// page to lead them to.
	safe := func(typed any) string {
		if text, plain := plainText(typed); plain {
			return text
		}
		return ""
	}
	fields := map[string]string{"companyName": safe(app["companyName"]), "applicantName": safe(app["applicantName"]), "signInEmail": mailbox, "storeName": name}
	if field := linkField(m.kind); field != "" {
		host, refused, err := p.siteHost(ctx, conf.account, conf.site)
		if err != nil {
			return msg, as, err
		}
		if refused != "" {
			return hold(heldSite)
		}
		url, expires, err := p.newLink(ctx, *m, host)
		if err != nil {
			return msg, as, err
		}
		if fields[field] = url; m.kind == mailTerms {
			// In UTC, as the store's page shows it, so both name one day.
			fields["termsExpiresOn"] = expires.UTC().Format("January 2, 2006")
		}
	}
	if msg, err = template.RequestEmail(fields, linkField(m.kind)); err != nil {
		return hold(heldTemplate)
	}
	msg.To = mailbox
	return msg, as, nil
}

// recordMail is record for an email to an applicant. Here a row somebody has
// written since is an error, IsRowVersionChanged: a person who has an email sent
// is told, and a pass leaves it to the other.
func (p *Provider) recordMail(ctx context.Context, was, now applicantMail) error {
	kept, end := context.WithTimeout(context.WithoutCancel(ctx), noticeWriteLimit)
	defer end()
	id := mailID(now.application, now.kind)
	row := map[string]any{
		"emailId": id, "ownerUserId": now.owner, "accountId": now.account, "siteId": now.site, "storeId": now.store, "applicationId": now.application,
		"kind": now.kind, "attempt": now.attempt, "requestedBy": now.by, "dueAt": stamp(now.applied), "status": now.status, "reason": now.reason, "statusAt": stamp(now.since),
	}
	switch now.status {
	case noticeSent, noticeDelivered, noticeUnreported:
		now.opens = now.attempt
	}
	row["linkAttempt"] = now.opens
	if !now.sent.IsZero() {
		row["sentAt"] = stamp(now.sent)
	}
	if !now.next.IsZero() {
		row["nextLookAt"] = stamp(now.next)
	}
	err := p.write(memql.ContextWithRowVersionFence(kept, applicantEmailConcept, id, was.version), "recordApplicantEmail", applicantEmailConcept, id, row)
	if memql.IsRowVersionChanged(err) {
		return err
	}
	if trouble := now.trouble(); trouble != "" && (trouble != was.trouble() || now.attempt != was.attempt) {
		p.log().Warn(ApplicantNotToldLine, "component", "wholesale", "storeId", now.store, "applicationId", now.application, "email", now.kind,
			"status", now.status, "reason", now.reason)
	}
	return err
}

// callerOf is who made a call, or "".
func callerOf(ctx context.Context) string {
	if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil {
		return userRef(ac.UserId)
	}
	return ""
}
