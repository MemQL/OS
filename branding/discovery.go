package branding

import (
	"context"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery"
)

func init() {
	discovery.Register(discovery.App{Protected: []discovery.Protected{
		{ID: "createKit", Title: "Create a brand kit", Operations: "brandKitCreate", Check: mayCreateKit},
		{ID: "editKit", Title: "Edit the selected brand kit", Operations: "brandKitUpdate brandKitSetPalette", Check: mayEditKit},
		{ID: "assets", Title: "Manage brand assets", Operations: "brandAssetUpload brandAssetDelete", Check: mayEditKit},
		{ID: "downloads", Title: "Open protected assets and outputs", Operations: "brandAssetRead brandOutputRead", Check: mayReadKit},
	},

		ID: "branding", Domain: "branding", Provider: "branding", Name: "Branding",
		Purpose:  "Inspect brand kits and their available outputs.",
		Resource: "app:branding", RecordType: "kit", Inspect: inspectKit, Kinds: objectKinds, Pages: ownPages,
		Check: func(ctx context.Context, r discovery.Request) bool {
			s, ok := r.Engine.IntegrationByName("branding").(*service)
			if !ok {
				return false
			}
			_, err := s.authorize(ctx, r.Session.Person, accountPrefix+r.Session.Account.AccountID, false)
			return err == nil
		}, Tasks: []discovery.Binding{
			{Channel: "builtin", Operation: "brandKitResolve", Subject: "brand kit", Intent: "read", Effect: "Read the selected active kit.", Shape: "one", RequiresRecord: true,
				Inputs: map[string]string{"accountId": discovery.Account, "kitId": discovery.Record, "revision": discovery.Fixed}, Outputs: []string{"kitId", "name", "revision", "isDefault", "offered"}, Variants: readSelected},
			{Channel: "builtin", Operation: "brandOutputList", Subject: "brand outputs", Intent: "selected", Effect: "Inspect outputs for this kit.", Shape: "one", RequiresRecord: true,
				Inputs: map[string]string{"accountId": discovery.Account, "kitId": discovery.Record, "revision": discovery.Fixed}, Outputs: []string{"kitId", "revision", "outputs"}, Variants: readSelected},
			{Channel: "builtin", Operation: "brandKitSelectDefault", Subject: "brand kit", Intent: "default", Effect: "Make this kit the account default.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs: map[string]string{"accountId": discovery.Account, "kitId": discovery.Record, "expectedDefaultId": discovery.Fixed}, Outputs: []string{"kitId", "isDefault"}, Affects: []string{"brandKitList", "brandKitResolve", "interfaceLookRead"}, Variants: changeKit(true)},
			{Channel: "builtin", Operation: "brandKitDelete", Subject: "brand kit", Intent: "archive", Effect: "Archive the selected kit. The current default is preserved.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs: map[string]string{"accountId": discovery.Account, "kitId": discovery.Record, "expectedRevision": discovery.Fixed}, Outputs: []string{"kitId", "status"}, Affects: []string{"brandKitList", "brandKitResolve"}, Variants: changeKit(false)},
			{Channel: "builtin", Operation: "brandKitResolve", Subject: "brand kit", Intent: "default", Effect: "Inspect the current default kit.", Shape: "one",
				Inputs: map[string]string{"accountId": discovery.Account, "kitId": discovery.Previous, "revision": discovery.Previous}, Outputs: []string{"kitId", "name", "isDefault", "revision", "offered"}, Variants: useDefault},
			{Channel: "builtin", Operation: "brandOutputList", Subject: "brand outputs", Intent: "list", Effect: "List the outputs of the default kit.", Shape: "one",
				Inputs: map[string]string{"accountId": discovery.Account, "kitId": discovery.Previous, "revision": discovery.Previous}, Outputs: []string{"kitId", "revision", "outputs"}, Variants: useDefault},
			{
				Channel: "builtin", Operation: "brandKitList",
				Subject: "brand kit", Intent: "list",
				Effect: "List active kits and the account default.", Shape: "many",
				Inputs:  map[string]string{"accountId": discovery.Account},
				Outputs: []string{"kitId", "name"},
			},
		}})
}

// An archived kit is neither listed nor read, and nothing restores it. The
// state of a kit that can be read is whether it is the account's default.
var objectKinds = []discovery.Kind{{
	ID: "kit", Name: "brand kit", Plural: "brand kits", List: "brandKitList.list", Read: "brandKitResolve.read",
	Title: "name", States: []discovery.State{{Field: "isDefault", Values: []discovery.Value{
		{Value: false, Meaning: "Not the account's default kit"},
		{Value: true, Meaning: "The account's default kit"},
	}}},
	Changes: []string{"brandKitSelectDefault.default", "brandKitDelete.archive"},
	Final:   []string{"brandKitDelete.archive"},
}}

func useDefault(context.Context, discovery.Request) []discovery.Variant {
	return []discovery.Variant{{Omit: []string{"kitId", "revision"}}}
}

type kitFacts struct {
	revision, selected string
	canChange          bool
}

func inspectKit(ctx context.Context, r discovery.Request) any {
	s, ok := r.Engine.IntegrationByName("branding").(*service)
	if !ok {
		return nil
	}
	id, err := kitID(r.Target.ID)
	if err != nil {
		return nil
	}
	account := accountPrefix + r.Session.Account.AccountID
	// The internal storage reader is only constructed after full account
	// admission, as in the execution path. Never load assets or write outputs.
	ctx, failures, member, err := s.admit(ctx, r.Session.Person, account, false)
	if err != nil {
		return nil
	}
	c := catalog{ctx: auth.ContextWithInternalOrigin(ctx), rows: engineRows{s.engine}, starter: starterKit(account, member.Name), failures: failures}
	if c.loadDefault() != nil {
		return nil
	}
	k, err := c.read(id)
	if err != nil || k.ID != id || failures.Err() != nil {
		return nil
	}
	_, err = s.authorize(ctx, r.Session.Person, account, true)
	return kitFacts{revision: k.Revision, selected: c.selected, canChange: err == nil && failures.Err() == nil && id != c.selected}
}
func readSelected(_ context.Context, r discovery.Request) []discovery.Variant {
	if _, ok := r.Facts.(kitFacts); !ok {
		return nil
	}
	// An unsaved starter has no historical row to pin.
	return []discovery.Variant{{Omit: []string{"revision"}}}
}
func changeKit(selectDefault bool) func(context.Context, discovery.Request) []discovery.Variant {
	return func(_ context.Context, r discovery.Request) []discovery.Variant {
		f, ok := r.Facts.(kitFacts)
		if !ok || !f.canChange {
			return nil
		}
		fixed := map[string]any{"expectedRevision": f.revision}
		if selectDefault {
			fixed = map[string]any{"expectedDefaultId": f.selected}
		}
		return []discovery.Variant{{Fixed: fixed}}
	}
}

func mayCreateKit(ctx context.Context, r discovery.Request) bool {
	s, ok := r.Engine.IntegrationByName("branding").(*service)
	if !ok {
		return false
	}
	_, err := s.authorize(ctx, r.Session.Person, accountPrefix+r.Session.Account.AccountID, true)
	return err == nil
}
func mayReadKit(_ context.Context, r discovery.Request) bool { _, ok := r.Facts.(kitFacts); return ok }
func mayEditKit(ctx context.Context, r discovery.Request) bool {
	return mayReadKit(ctx, r) && mayCreateKit(ctx, r)
}

// The default kit and the protected workflows are the app's own pages. A
// workflow that creates or edits a kit keeps its whole title: its object
// alone would name the kit itself.
var ownPages = []discovery.Page{
	{ID: "default", Name: "Default kit", Tasks: []string{"brandKitResolve.default", "brandOutputList.list"}},
	{ID: "createKit", Name: "Create a brand kit", Workflows: []string{"branding.createKit"}},
	{ID: "editKit", Name: "Edit the selected brand kit", Workflows: []string{"branding.editKit"}},
	{ID: "assets", Name: "Brand assets", Workflows: []string{"branding.assets"}},
	{ID: "downloads", Name: "Protected assets and outputs", Workflows: []string{"branding.downloads"}},
}
