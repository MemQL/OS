package campaigns

// guard.go -- the write guard of every campaigns row. alpha.6 checks no
// campaigns rule by itself: that a write is the app's own, that a row stays in
// its organization, and that the rows it names are in that organization too.

import (
	"context"
	"fmt"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// permitKey is the context key of a write's permit. Only Store.write puts one
// in a context, on the context of its one Execute.
type permitKey struct{}

// permit is the app's word that one write is its own: the mutation, the row
// and the account it was made for, as bare ids.
type permit struct{ mutation, id, account string }

// denied answers a write the app did not make, or one its writer may not make.
var denied = fmt.Errorf("%w: no access to email in this account", memql.ErrCapabilityNotHeld)

// invalid answers a write that names what it may not.
func invalid(message string) error {
	return fmt.Errorf("%w: %s", memql.ErrInvalidArgument, message)
}

// guardWrite runs on every write to a campaigns row, a direct insert as well as
// a named mutation: the engine calls it with the row as it will be stored. Its
// reads are the writer's own, on a fresh snapshot, so a row the writer cannot
// read is one it cannot name, but for a website where places decide.
func guardWrite(ctx context.Context, w *memql.GuardedWrite) error {
	p, permitted := ctx.Value(permitKey{}).(permit)
	ac, _ := auth.AccessFromContext(ctx)
	return checkWrite(ctx, guarded{
		Concept:   w.Concept,
		Mutation:  w.Mutation,
		ID:        w.ID,
		Prior:     w.Prior,
		Row:       w.Row(),
		Permit:    p,
		Permitted: permitted,
		Internal:  auth.OriginFromContext(ctx).IsInternal(),
		Instance:  ac != nil && ac.Synthetic,
		Holds:     holdsFor(ctx, w),
		Read: func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
			query, err := parser.RenderCall("query "+op, args)
			if err != nil {
				return nil, err
			}
			// Where places decide, whoever sets sending up names a website without
			// being shown it. Their part was asked before this (checkWrite), and the
			// website is held to the row's organization after it.
			if op == "siteById" {
				if ctx, err = asInstanceByPlace(ctx, "guard"); err != nil {
					return nil, err
				}
			}
			res, err := w.Engine.Execute(memql.ContextWithFreshRead(ctx), query)
			if err != nil {
				return nil, err
			}
			return memql.MaterializeRows(res), nil
		},
	})
}

// guarded is one write as checkWrite judges it.
type guarded struct {
	Concept, Mutation, ID string
	Prior, Row            map[string]any
	Permit                permit
	Permitted, Internal   bool // a permit was in the context; the write has internal origin
	Instance              bool // the writer is the instance: a synthetic access context
	// Holds answers whether the writer holds a part in an account.
	Holds func(account, resource string) bool
	// Read runs one of the app's queries as the writer, on a fresh read.
	Read func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error)
}

// checkWrite admits a write only when the app made it, for this mutation and
// row, with internal origin; for a suppression, only as the instance. Any other
// row stays in the one account its permit names, an owner-made row asks for its
// part there, and every row it names must be readable and in that account.
func checkWrite(ctx context.Context, g guarded) error {
	if !g.Permitted || g.Permit.mutation != g.Mutation || g.Permit.id != bare(g.ID) {
		return denied
	}
	if !g.Internal {
		return denied
	}
	class := rowClasses[g.Concept]
	if class == instanceOnly {
		if !g.Instance {
			return denied
		}
		return nil
	}
	account := bare(str(g.Row, "accountId"))
	if account == "" {
		return invalid("choose an organization")
	}
	if g.Permit.account != account {
		return denied
	}
	if prior := bare(str(g.Prior, "accountId")); prior != "" && prior != account {
		return invalid("campaigns rows cannot move between organizations")
	}
	if class == ownerMade && !g.Holds(account, partOf(g)) {
		return discovery.Refusal(denied, "campaigns/"+strings.TrimPrefix(partOf(g), appResource+"/"))
	}
	return checkReferences(ctx, g, account)
}

// partOf is the part an owner-made row asks of its writer. A series is written
// with one part and switched on or off with another, and a newsletter is a
// series that only sending makes.
func partOf(g guarded) string {
	switch g.Concept {
	case "v1:campaigns:journey":
		if g.Mutation == "setJourneyStatus" || isNewsletter(g.Row) {
			return sendPart
		}
		return writePart
	case "v1:campaigns:audience", "v1:campaigns:template":
		return writePart
	}
	return setUpPart
}

// reference is a field of a row that names another row, and how that row is
// read.
type reference struct {
	field string // the field naming the row
	query string // the query that reads it
	arg   string // the query's one argument
	// by is the field of this row the query is given, when the named row is
	// read by another key; the row read must then be the one field names.
	by string
	// optional: left empty, the field names nothing and is not read.
	optional bool
}

// references are the rows each concept names, in the order they are read.
// Related rows must agree even for an operator who may read both
// organizations: otherwise one organization's journey could mail another's
// list.
var references = map[string][]reference{
	"v1:campaigns:recipient": {
		{field: "audienceId", query: "audienceById", arg: "audienceId"},
	},
	"v1:campaigns:consentEvent": {
		{field: "recipientId", query: "recipientById", arg: "recipientId", optional: true},
	},
	"v1:campaigns:delivery": {
		{field: "recipientId", query: "recipientById", arg: "recipientId"},
		{field: "templateId", query: "templateById", arg: "templateId", optional: true},
		{field: "senderIdentityId", query: "senderIdentityById", arg: "senderIdentityId", optional: true},
	},
	"v1:campaigns:newsletterBinding": {
		{field: "siteId", query: "siteById", arg: "siteId"},
		{field: "audienceId", query: "audienceById", arg: "audienceId"},
		{field: "testingAudienceId", query: "audienceById", arg: "audienceId", optional: true},
	},
	"v1:campaigns:newsletterSignup": {
		{field: "newsletterId", query: "newsletterForSite", arg: "siteId", by: "siteId"},
		{field: "recipientId", query: "recipientById", arg: "recipientId"},
		{field: "audienceId", query: "audienceById", arg: "audienceId"},
	},
	"v1:campaigns:journeyEnrollment": {
		{field: "journeyId", query: "journeyById", arg: "journeyId"},
		{field: "recipientId", query: "recipientById", arg: "recipientId"},
	},
	emailLinksConcept: {
		{field: "siteId", query: "siteById", arg: "siteId"},
	},
}

// checkReferences reads each row the written row names, as the writer: one it
// cannot read is unavailable, and one in another account is refused.
func checkReferences(ctx context.Context, g guarded, account string) error {
	for _, ref := range references[g.Concept] {
		named := bare(str(g.Row, ref.field))
		if named == "" && ref.optional {
			continue
		}
		key := named
		if ref.by != "" {
			key = bare(str(g.Row, ref.by))
		}
		if named == "" || key == "" {
			return invalid(ref.field + " is unavailable")
		}
		rows, err := g.Read(ctx, ref.query, map[string]any{ref.arg: key})
		if err != nil {
			return fmt.Errorf("campaigns: reading the %s: %w", ref.field, err)
		}
		if len(rows) != 1 || (ref.by != "" && bare(str(rows[0], "id")) != named) {
			return invalid(ref.field + " is unavailable")
		}
		if bare(str(rows[0], "accountId")) != account {
			return invalid(ref.field + " must belong to the same organization")
		}
	}
	return nil
}

// holdsFor answers whether the writer holds a part in an account. Only the
// instance acting with no person behind it, a synthetic access context such as
// a seed's, holds every part. A writer the engine marks as system is not enough:
// an automation run for a person is one too and keeps that person's parts, and
// a write with no access context is asked like any other. A copy of deployables'
// (guard_site.go), which is not exported.
func holdsFor(ctx context.Context, w *memql.GuardedWrite) func(account, resource string) bool {
	if ac, ok := auth.AccessFromContext(ctx); ok && ac.Synthetic {
		return func(string, string) bool { return true }
	}
	return func(account, resource string) bool {
		return w.OrganizationCapable(account, "execute", resource)
	}
}
