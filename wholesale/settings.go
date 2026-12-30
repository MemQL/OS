package wholesale

// settings.go -- setting a store up: opening or closing its applications,
// through the site its program belongs to, and the fields it declares.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/wholesale/fields"
)

const (
	// ChangedWhileEditingSentence refuses a set-up that lost its fence: the
	// row changed between the read and the write.
	ChangedWhileEditingSentence = "These settings changed while you were editing. Reload and try again."
	// AnotherOwnerSentence refuses a set-up that would tie a store's settings
	// to a site of another owner than theirs: a row keeps its owner.
	AnotherOwnerSentence = "That site belongs to another owner than this store's wholesale program."
	// SettingsWrittenLine is the line every settings write leaves once it is
	// written: the store, the site, who wrote, whether the store takes
	// applications, the names of the fields it seals and whether its declared
	// fields changed. It never carries a value.
	SettingsWrittenLine = "wholesale: a store's settings were written"
)

// errAnotherOrganization refuses a site of another account than the one the
// store's settings are tied to.
var errAnotherOrganization = errors.New("wholesale: the site belongs to another organization than the store's wholesale settings")

// setSettings writes one store's settings row: it sets the store up.
//
// The cluster's operators and trusted server code only, refused before
// anything is read. Where places decide it is for whoever may set wholesale up in
// the site's account (storeSite). The write runs at internal origin, which the row gate
// does not owner-check, so without this check any caller who reaches the
// builtin could open, close or move any store's program. A set-up that
// changes the fields the store declares, which say what is sealed, is also
// for whoever holds the reveal part in the store's account alone.
func (p *Provider) setSettings(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	if err := mayConfigureStores(ctx); err != nil {
		return nil, err
	}
	storeID := bareID(trimmed(args["storeId"]))
	if storeID == "" {
		return nil, errors.New("wholesale: storeId is required; settings are per store")
	}
	open, ok := args["applicationsOpen"].(bool)
	if !ok {
		return nil, errors.New("wholesale: applicationsOpen must be a bool")
	}
	// The fields the store declares, when the set-up names them: held to the
	// rules before anything is read, and stored whole, an empty list clearing
	// them. A set-up that names none keeps those the row holds, as they are,
	// so opening or closing a store never drops them.
	named := args["fields"] != nil
	var declared []map[string]any
	if named {
		decl, err := fields.Parse(args["fields"])
		if err == nil {
			err = checkDeclaration(decl)
		}
		if err != nil {
			return nil, fmt.Errorf("wholesale: the declared fields are refused: %w", err)
		}
		declared = fields.Values(decl)
	}
	site, err := p.storeSite(ctx, trimmed(args["siteId"]), storeID, "set-up")
	if err != nil {
		return nil, err
	}
	siteID := bareID(trimmed(site["id"]))
	// A new row is the store's merchant's: the owner of the site it is tied
	// to, in that site's account.
	owner := userRef(trimmed(site["ownerUserId"]))
	if owner == "" {
		return nil, fmt.Errorf("wholesale: site %q names no owner, so there is no merchant to own store %q's wholesale settings",
			siteID, storeID)
	}
	account := accountRef(trimmed(site["accountId"]))
	if account == "" {
		return nil, fmt.Errorf("wholesale: site %q belongs to no organization, and a store's wholesale program belongs to one; "+
			"tie the site to its organization first", siteID)
	}
	// The existing row is read as the system, at the id the write goes to:
	// whose it is decides the write, whoever can read it.
	existing, err := p.settingsRowAt(checks(ctx), storeID)
	if err != nil {
		return nil, err
	}
	var version time.Time
	if existing != nil {
		version = rowTime(existing["createdAt"])
		if version.IsZero() {
			return nil, fmt.Errorf("wholesale: store %q's settings carry no version to save against; reload and try again", storeID)
		}
		// The row keeps its account, so it is tied only to a site of it.
		if held := bareID(trimmed(existing["accountId"])); held != "" && held != bareID(account) {
			return nil, fmt.Errorf("%w: site %q belongs to another organization than store %q's wholesale settings",
				errAnotherOrganization, siteID, storeID)
		}
		// And its owner: the operator who changed a setting never becomes the
		// owner, and another owner's site would split the two.
		if held := userRef(trimmed(existing["ownerUserId"])); held != "" {
			if held != owner {
				return nil, errors.New(AnotherOwnerSentence)
			}
			owner = held
		}
	}
	// Fenced on what it read: an existing row on its version, an absent row
	// on its absence. A write that lands between the read and this one is not
	// overwritten; the set-up is refused, and the operator reloads.
	row := map[string]any{
		"settingsId":       storeID,
		"ownerUserId":      owner,
		"storeId":          storeID,
		"siteId":           siteID,
		"accountId":        account,
		"applicationsOpen": open,
	}
	switch {
	case named:
		row["applicationFields"] = declared
	case existing != nil && existing["applicationFields"] != nil:
		row["applicationFields"] = existing["applicationFields"]
	}
	// A change of the declared fields is asked for here, before the write, as
	// the app's guard asks it of the write itself: the guard stays the
	// authority. Opening or closing a store keeps its fields and asks for no
	// part beyond the manage part the builtin requires.
	changed := !sameFields(existing["applicationFields"], row["applicationFields"])
	if changed && !p.mayReveal(ctx, account) {
		if !discovery.NeedsDataRight() {
			return nil, discovery.NotPermitted("wholesale/reveal")
		}
		return nil, fmt.Errorf("%w: wholesale: only whoever may reveal a store's sealed fields changes the fields it declares: "+
			"that needs execute on %s in account %q. Opening or closing store %q without naming fields needs the manage part alone",
			memql.ErrCapabilityNotHeld, revealPart, account, storeID)
	}
	fenced := memql.ContextWithRowVersionFence(ctx, settingsConcept, storeID, version)
	if err := p.write(fenced, "setWholesaleSettingsRow", settingsConcept, storeID, row); err != nil {
		if memql.IsRowVersionChanged(err) {
			return nil, errors.New(ChangedWhileEditingSentence)
		}
		return nil, err
	}
	by := ""
	if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil {
		by = userRef(ac.UserId)
	}
	p.log().Info(SettingsWrittenLine, "component", "wholesale", "storeId", storeID, "siteId", siteID, "by", by,
		"applicationsOpen", open, "sealedFields", sealedNames(row["applicationFields"]), "fieldsChanged", changed)
	return receipt("wholesale:settings:written", map[string]any{
		"settingsId":       storeID,
		"storeId":          storeID,
		"siteId":           siteID,
		"accountId":        account,
		"applicationsOpen": open,
	})
}

// mayReveal asks, before the write, what the app's guard asks of a change of
// the declared fields (holdsFor): whether the caller holds the reveal part in
// account, with the reads every part of an app there rests on, or is the
// instance acting with no person behind it.
func (p *Provider) mayReveal(ctx context.Context, account string) bool {
	if synthetic(ctx) {
		return true
	}
	return p.capable != nil && p.capable(ctx, account, auth.VerbRead, auth.ResourceData) &&
		p.capable(ctx, account, auth.VerbRead, "app:wholesale") && p.capable(ctx, account, auth.VerbExecute, revealPart)
}

// sealedNames are the names of the fields a declaration seals, in its order,
// and none for a list that does not read as a declaration.
func sealedNames(declaration any) []string {
	decl, _ := fields.Parse(declaration)
	names := []string{}
	for _, f := range decl {
		if f.Sealed {
			names = append(names, f.Name)
		}
	}
	return names
}

// mayConfigureStores admits internal origin or one of the cluster's
// operators. Where places decide it admits everybody: the permission is asked for in the
// account of the store, once that is known.
func mayConfigureStores(ctx context.Context) error {
	if !discovery.NeedsDataRight() || auth.OriginFromContext(ctx).IsInternal() || isClusterOperator(ctx) {
		return nil
	}
	return errors.New("wholesale: a store's wholesale settings are set by the cluster's operators")
}

// isClusterOperator reports whether the caller is one of the cluster's own
// operators.
func isClusterOperator(ctx context.Context) bool {
	ac, ok := auth.AccessFromContext(ctx)
	return ok && ac != nil && auth.IsClusterOperator(ac.Role)
}

var errNoSite = errors.New("wholesale: siteId is required: the act is judged against the organization of the store's site")

// storeSite is siteServingStore for whoever has this permission of Wholesale, by its id.
// Where places decide they need not be shown websites: the instance reads this one, by its
// id, and the permission is asked for in its account. One in an account where they don't
// have it is told as one that is not there. Trusted server code reads as it is.
func (p *Provider) storeSite(ctx context.Context, siteID, storeID, permission string) (site map[string]any, err error) {
	if discovery.NeedsDataRight() || auth.OriginFromContext(ctx).IsInternal() {
		return p.siteServingStore(ctx, siteID, storeID)
	}
	if strings.TrimSpace(siteID) == "" {
		return nil, errNoSite
	}
	err = discovery.Reads(ctx, func(ctx context.Context) error {
		reading, err := discovery.InstanceFor(ctx, "system:wholesale:site")
		if err != nil {
			return err
		}
		found, err := p.one(reading, "siteById", map[string]any{"siteId": bareID(siteID)})
		if err != nil {
			return err
		}
		if account := trimmed(found["accountId"]); account == "" || !p.permitted(ctx, account, permission) {
			if err := discovery.NotThere("wholesale"); err != nil {
				return err
			}
			return fmt.Errorf("%w: wholesale: site %q is not readable by this caller", memql.ErrCapabilityNotHeld, siteID)
		}
		if !servesStore(found, storeID) {
			return fmt.Errorf("wholesale: site %q is not bound to store %q", siteID, storeID)
		}
		site = found
		return nil
	})
	return site, err
}

// permitted says whether the caller has a permission of Wholesale in an account.
func (p *Provider) permitted(ctx context.Context, account, permission string) bool {
	return discovery.Permitted(ctx, discovery.Asks(p.capable), account, "wholesale/"+permission)
}

// siteServingStore reads the named site under ctx and checks that it serves
// the store, through its serving or its preview binding.
func (p *Provider) siteServingStore(ctx context.Context, siteID, storeID string) (map[string]any, error) {
	siteID = strings.TrimSpace(siteID)
	if siteID == "" {
		return nil, errNoSite
	}
	site, err := p.one(ctx, "siteById", map[string]any{"siteId": bareID(siteID)})
	if err != nil {
		return nil, err
	}
	if site == nil {
		return nil, fmt.Errorf("wholesale: site %q is not readable by this caller", siteID)
	}
	if !servesStore(site, storeID) {
		return nil, fmt.Errorf("wholesale: site %q is not bound to store %q", siteID, storeID)
	}
	return site, nil
}

// settingsRowAt is a store's one settings row, read under ctx at the bare
// store id, or nil when there is none.
func (p *Provider) settingsRowAt(ctx context.Context, storeID string) (map[string]any, error) {
	return p.one(ctx, "wholesaleSettingsById", map[string]any{"settingsId": bareID(storeID)})
}
