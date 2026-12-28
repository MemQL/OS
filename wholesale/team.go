package wholesale

// team.go -- naming where a store's team is told of a new application. It is a
// row of its own, apart from the store's settings: an earlier version of the app
// refuses to write a settings row that holds a field it does not know, and would
// then neither open nor close the store.

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"regexp"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/email"
)

const (
	teamConcept = "v1:wholesale:wholesaleTeam"
	// TeamWrittenLine is the line every change of a store's team leaves once it is
	// written: the store, who made it and whether the team is told. It never
	// carries the address.
	TeamWrittenLine = "wholesale: where a store's team is told was written"
)

// setTeam names where one store's team is told of a new application and the
// sender of its notices or, with an empty address, that nobody is told.
//
// It is for whoever sets a store up, refused before anything is read. The store
// is read as the caller, and its settings say whose the team's row is. No
// refusal repeats the address.
func (p *Provider) setTeam(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	if err := mayConfigureStores(ctx); err != nil {
		return nil, err
	}
	storeID := bareID(trimmed(args["storeId"]))
	if storeID == "" {
		return nil, errors.New("wholesale: storeId is required; a team is a store's")
	}
	// A call that says nothing of an address is a mistake, not a wish to clear it.
	if args["email"] == nil {
		return nil, errors.New("wholesale: email is required: the address the store's team is told at, or an empty one to tell nobody")
	}
	team := teamOf(args)
	if (team.address == "") != (team.senderID == "") {
		return nil, errors.New("wholesale: a team's address and the sender of its notices are set together, and cleared together by an empty address")
	}
	if team.address != "" && !plainMailbox(team.address) {
		return nil, errors.New("wholesale: the team's address is not one plain email address: only letters, digits and . _ + - before the @, nothing that reads as a web address, and a public domain")
	}
	var store map[string]any
	account := ""
	read := func(ctx context.Context) (err error) {
		store, err = p.settingsRowAt(ctx, storeID)
		account = accountRef(trimmed(store["accountId"]))
		return err
	}
	var err error
	if discovery.NeedsDataRight() || auth.OriginFromContext(ctx).IsInternal() {
		err = read(ctx)
	} else {
		err = discovery.Reads(ctx, func(ctx context.Context) error {
			if err := read(ctx); err != nil {
				return err
			}
			if account != "" && !p.permitted(ctx, account, "set-up") {
				return fmt.Errorf("%w: wholesale: setting a store up takes the permission for it", memql.ErrCapabilityNotHeld)
			}
			return nil
		})
	}
	if err != nil {
		return nil, err
	}
	if account == "" {
		return nil, fmt.Errorf("wholesale: store %q has no wholesale settings that tie it to an organization; set the store up first", storeID)
	}
	if team.address != "" {
		if err := p.mayTell(checks(ctx), account, team); err != nil {
			return nil, err
		}
	}
	// Fenced on what it read: the row's version, or its absence.
	existing, err := p.one(checks(ctx), "wholesaleTeamById", map[string]any{"teamId": storeID})
	if err != nil {
		return nil, err
	}
	fenced := memql.ContextWithRowVersionFence(ctx, teamConcept, storeID, rowTime(existing["createdAt"]))
	// Both always, "" for none: a field a write leaves out keeps its stored value.
	err = p.write(fenced, "setWholesaleTeamRow", teamConcept, storeID, map[string]any{
		"teamId": storeID, "ownerUserId": trimmed(store["ownerUserId"]), "storeId": storeID, "accountId": account,
		"email": team.address, "senderId": team.senderID,
	})
	if memql.IsRowVersionChanged(err) {
		return nil, errors.New(ChangedWhileEditingSentence)
	}
	if err != nil {
		return nil, err
	}
	by := ""
	if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil {
		by = userRef(ac.UserId)
	}
	told := team.address != ""
	p.log().Info(TeamWrittenLine, "component", "wholesale", "storeId", storeID, "by", by, "told", told)
	return receipt("wholesale:team:written", map[string]any{"storeId": storeID, "told": told})
}

// storeTeam is where a store's team is told of a new application, and the
// sending identity the notice goes out as, by its bare id. Both are empty when
// nobody is told.
type storeTeam struct{ address, senderID string }

// teamOf is what a team's row, or a call that names one, holds of it.
func teamOf(row map[string]any) storeTeam {
	return storeTeam{trimmed(row["email"]), bareID(trimmed(row["senderId"]))}
}

// mayTell refuses a team no notice could reach: its sender is an active one of
// the store's organization, with another address than the team's.
func (p *Provider) mayTell(ctx context.Context, account string, team storeTeam) error {
	as, active, err := p.noticeSender(ctx, account, team.senderID)
	if err != nil {
		return err
	}
	if !active {
		return fmt.Errorf("wholesale: %q is no active sender of the store's organization", team.senderID)
	}
	if sameAddress(as.Address, team.address) {
		return errors.New("wholesale: a notice goes out from another address than the one it goes to; name another sender")
	}
	return nil
}

// noticeSender is the mailbox an organization's notices go out as, read under
// ctx, and whether they may: the sending identity is there, is that
// organization's and is not turned off.
func (p *Provider) noticeSender(ctx context.Context, account, senderID string) (email.SendAs, bool, error) {
	row, err := p.one(ctx, "senderIdentityById", map[string]any{"senderIdentityId": senderID})
	if err != nil || row == nil {
		return email.SendAs{}, false, err
	}
	as := email.SendAs{AccountID: bareID(account), Address: trimmed(row["address"]), FromName: trimmed(row["fromName"])}
	return as, bareID(trimmed(row["accountId"])) == as.AccountID && trimmed(row["status"]) != "disabled", nil
}

// mailboxShape is a mailbox at a public domain, in plain letters, digits and the
// four marks that addresses commonly hold. A mail reader may not know any other
// for a mailbox, and then makes a web link of a part of it: of the start of
// "example.test/pay@example.test", and of "example.test@1.2", whose domain cannot
// be one. One that shows the notice as a page may take the start of
// "example.test&x@example.test" for one too, since an & is written longer there. A
// name in other letters has a plain spelling, which begins with xn--, but not
// every reader knows that for the ending of a domain.
var mailboxShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}@((xn--)?[A-Za-z0-9]+(-[A-Za-z0-9]+)*\.)+[A-Za-z]{2,}$`)

// pageShape is what a mail reader makes a web link of in an address of that shape
// too: the start of a server's name, and what is left beside a part that is longer
// than one can be.
var pageShape = regexp.MustCompile(serverStart + `|[^.@]{64}`)

// plainMailbox reports whether an address is one bare mailbox, with no name,
// comment, quoting or second address, and no longer than one can be.
func plainMailbox(address string) bool {
	_, err := mail.ParseAddress(address)
	return err == nil && len(address) <= 254 && mailboxShape.MatchString(address) && !pageShape.MatchString(address)
}
