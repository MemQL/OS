package pipelines

// ended_notice.go -- the letter about sources whose GitHub connection has ended. It goes to the
// people who can connect them again: the Instance Owner and Developers, or where places decide
// everybody who may connect repositories (by_place.go). The Instance Owner hears of
// those too that they cannot connect, so that none ends without anybody knowing. What one check of the
// sources finds ended is one letter to each of them. A source says when everybody was told of it
// (package.connectionToldAt). Until then each check hands the letters over again, and the email app
// sends none of them twice.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/email"
)

// EndedNotToldLine is the line of a check after which somebody still has to be told. The next check
// tries again.
const EndedNotToldLine = "pipelines: a source needs another GitHub connection, and not everybody was told of it"

// endedLetterLimit is how long the hand-over of one letter may take.
const endedLetterLimit = 30 * time.Second

// tellOfEnded writes about every source whose connection has ended and that does not say yet that
// everybody was told. An error means that somebody was not told, and is about them alone. While it is
// not decided whether this app is there, nobody holds a right of it, and the letters wait.
func (s *Sources) tellOfEnded(ctx context.Context) error {
	if appNow() != auth.AppOn {
		return nil
	}
	rows, err := s.query(ctx, "packagesTrackingRepos", nil)
	if err != nil {
		return err
	}
	untold := map[string][]map[string]any{} // by when the check began that found them
	names := map[string]string{}            // of their organizations
	for _, row := range rows {
		at := value(row, "connectionEndedAt")
		if value(row, "connectionEnded") == "" || at == "" || value(row, "connectionToldAt") != "" {
			continue
		}
		account := value(row, "accountId")
		if names[account], err = s.organization(ctx, account); errors.Is(err, errOrganizationClosed) {
			continue
		} else if err != nil {
			return err
		}
		untold[at] = append(untold[at], row)
	}
	if len(untold) == 0 {
		return nil
	}
	if s.mailer == nil {
		return errors.New("this instance has no email app")
	}
	readers := s.technicalSide
	if byPlace() {
		readers = s.connectors
	}
	people, err := readers(ctx)
	if err != nil {
		return err
	}
	from, err := s.ownSender(ctx)
	if err != nil {
		return err
	}
	var failures error
	for _, at := range slices.Sorted(maps.Keys(untold)) {
		failures = errors.Join(failures, s.tellOf(ctx, at, untold[at], names, people, from))
	}
	return failures
}

// tellOf writes one letter to each of the people about those of the sources that they can connect:
// that they are shown, and in whose organization they may add repositories and deploy. The Instance
// Owner's is about the others as well. Of whom that cannot be read now for all of them gets none yet:
// no letter is sent twice, so one about some of them would be their only one.
func (s *Sources) tellOf(ctx context.Context, at string, sources []map[string]any, names map[string]string, people []map[string]any, from email.SendAs) error {
	var failures error
	told, waits := map[string]bool{}, map[string]bool{}
	for _, person := range people {
		var theirs, others []map[string]any
		opens := true // the websites of all of theirs
		var unread error
		for _, source := range sources {
			can, err := s.asPerson(ctx, value(person, "id"), func(ctx context.Context) (bool, error) {
				account := value(source, "accountId")
				if byPlace() { // the letter alone tells them of the repository
					opens = opens && discovery.Permitted(ctx, discovery.Asks(s.may), account, "deployables/see")
					return s.mayConnect(ctx, account) == nil, nil
				}
				shown, err := s.query(ctx, "packageById", map[string]any{"packageId": value(source, "id")})
				return len(shown) == 1 && s.capable(ctx, account, "execute", "app:pipelines/repositories") && s.mayDeploy(ctx, account), err
			})
			if unread = errors.Join(unread, err); can {
				theirs = append(theirs, source)
			} else if value(person, "role") == string(auth.RoleOwner) {
				others = append(others, source)
			}
		}
		if unread != nil {
			failures = errors.Join(failures, unread)
			for _, source := range sources {
				waits[value(source, "id")] = true
			}
			continue
		}
		about := slices.Concat(theirs, others)
		if len(about) == 0 {
			continue
		}
		again, err := s.writeOfEnded(ctx, at, endedLetter(theirs, others, names, opens), person, from)
		failures = errors.Join(failures, err)
		for _, source := range about {
			told[value(source, "id")] = told[value(source, "id")] || err == nil
			waits[value(source, "id")] = waits[value(source, "id")] || again
		}
	}
	for _, source := range sources {
		id := value(source, "id")
		switch {
		case waits[id]:
		case !told[id]:
			failures = errors.Join(failures, fmt.Errorf("nobody was told of %s", id))
		default:
			fenced, err := sourceFence(auth.ContextWithInternalOrigin(ctx), source)
			if err == nil {
				err = s.write(fenced, "recordSourceConnectionTold", map[string]any{"packageId": id, "connectionToldAt": now()})
			}
			failures = errors.Join(failures, err)
		}
	}
	return failures
}

// writeOfEnded hands one letter over. Without an error its reader has it. With one they do not, or
// nobody can say, and again is whether a later check may change that.
func (s *Sources) writeOfEnded(ctx context.Context, at string, msg email.Message, person map[string]any, from email.SendAs) (again bool, err error) {
	ctx, over := context.WithTimeout(ctx, endedLetterLimit)
	defer over()
	msg.IntentID = "source-connection-ended:" + at + ":" + memql.BareShortId(value(person, "id"))
	msg.To = value(person, "primaryEmail")
	// It can be about fewer sources by now than when it was held. And however long the provider is out
	// of reach, it is tried again.
	msg.Revised, msg.RetriesUnreached = true, true
	err = s.mailer.Send(ctx, msg, from)
	if err == nil {
		return false, nil
	}
	if email.IsNotAccepted(err) {
		return !email.IsPermanent(err) || errors.Is(err, email.ErrNotConfigured) || email.IsKeyRefused(err), err
	}
	// It may have gone out, or one that said something else did.
	if record, ok := s.mailer.(email.DeliveryOutcomes); ok {
		if outcome, unread := record.DeliveryOutcome(ctx, msg, from); unread == nil && outcome == email.OutcomeAccepted {
			return false, nil
		}
	}
	return true, err
}

// endedLetter names the sources that its reader can connect. Of the others it says how many there are
// in which organization, and no more: its reader is not shown them. It leads to the websites only
// whoever opens them.
func endedLetter(theirs, others []map[string]any, names map[string]string, opens bool) email.Message {
	var list strings.Builder
	for _, source := range theirs {
		fmt.Fprintf(&list, "- %s: %s.\n", repositoryName(source), EndedReason(source))
	}
	elsewhere := map[string]int{}
	for _, source := range others {
		elsewhere[organizationName(names[value(source, "accountId")])]++
	}
	for _, organization := range slices.Sorted(maps.Keys(elsewhere)) {
		many, them := fmt.Sprintf("%d repositories", elsewhere[organization]), "them"
		if elsewhere[organization] == 1 {
			many, them = "1 repository", "it"
		}
		why := "You have no technical role there, so somebody who has one needs to connect"
		if byPlace() {
			why = "You may not connect repositories there, so somebody who may needs to connect"
		}
		fmt.Fprintf(&list, "- %s of %s. %s %s again.\n", many, organization, why, them)
	}
	msg := email.Message{Subject: fmt.Sprintf("%d repositories need another GitHub connection", len(theirs)+len(others)), TextBody: "MemQL can no longer read these repositories:\n\n" + list.String() + `
The websites that are built from them stay as they are. Changes to them are not built until somebody connects the repository again.
`}
	if len(theirs) != 0 && !opens {
		msg.TextBody += `
You can do that with a GitHub connection of your own. In MemQL, open Deployables and choose Repositories. You find every repository named here in Package placements.
`
	} else if len(theirs) != 0 {
		msg.TextBody += `
You can do that with a GitHub connection of your own. In MemQL, open Deployables, choose the website, and go to Repository connection. You also find every repository named here under Repositories, in Package placements.
`
	}
	if len(theirs)+len(others) == 1 {
		one := "A repository of "
		for organization := range elsewhere {
			one += organization
		}
		if len(theirs) == 1 {
			one = repositoryName(theirs[0])
		}
		msg.Subject = one + " needs another GitHub connection"
	}
	return msg
}

// organizationName is an organization as a letter names it.
func organizationName(name string) string {
	if name = strings.TrimSpace(name); name == "" || strings.ContainsFunc(name, unicode.IsControl) {
		return "another organization"
	}
	return name
}

// repositoryName is a source as GitHub names it.
func repositoryName(source map[string]any) string {
	repo, err := githubRepository(value(source, "repoUrl"))
	if err != nil {
		return memql.BareShortId(value(source, "id"))
	}
	return repo.owner + "/" + repo.name
}

// EndedReason is why a source can no longer be read with its connection, for people to read. It is
// empty while the source can be read, and names nobody.
func EndedReason(source map[string]any) string {
	switch why := value(source, "connectionEnded"); {
	case why == "":
		return ""
	case why == EndedPerson && byPlace():
		return "whoever connected it may no longer connect repositories in its organization"
	case why == EndedPerson:
		return "whoever connected it no longer has a technical role in its organization"
	case why == EndedRevoked:
		return "its GitHub connection was taken back"
	case value(source, "credentialId") == "":
		return "GitHub no longer shows it without a connection"
	}
	return "GitHub no longer accepts its connection"
}

// technicalSide is everybody who is the Instance Owner or a Developer now and has an address.
func (s *Sources) technicalSide(ctx context.Context) ([]map[string]any, error) {
	server, err := asPipeline(ctx)
	if err != nil {
		return nil, err
	}
	reading, failures := auth.ContextWithReadFailures(server)
	var people []map[string]any
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper} {
		rows, err := s.query(reading, "activeUsers", map[string]any{"role": string(role)})
		if err = cmp.Or(err, failures.Err()); err != nil {
			return nil, fmt.Errorf("the people on the technical side cannot be read now: %w", err)
		}
		for _, row := range rows {
			if value(row, "role") == string(role) && row["active"] != false && value(row, "suspendedAt") == "" && noticeAddress(value(row, "primaryEmail")) {
				people = append(people, row)
			}
		}
	}
	return people, nil
}

// ownSender is the mailbox that the letter comes from: the one of the sign-in letters, where this node
// is told it, and the newest sender of the instance's own organization that is not turned off.
func (s *Sources) ownSender(ctx context.Context) (email.SendAs, error) {
	const own = "self"
	if address := strings.TrimSpace(os.Getenv("MEMQL_IDENTITY_BROWSER_FROM")); noticeAddress(address) {
		return email.SendAs{AccountID: own, Address: address}, nil
	}
	rows, err := s.query(ctx, "senderIdentitiesForAccount", map[string]any{"accountId": own})
	if err != nil {
		return email.SendAs{}, fmt.Errorf("the senders of this instance cannot be read: %w", err)
	}
	for _, row := range rows {
		if same(value(row, "accountId"), own) && value(row, "status") != "disabled" && noticeAddress(value(row, "address")) {
			return email.SendAs{AccountID: own, Address: value(row, "address"), FromName: value(row, "fromName")}, nil
		}
	}
	return email.SendAs{}, errors.New("this instance has no sender")
}
