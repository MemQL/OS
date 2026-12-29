package deployables

// guard_site.go -- the rules of a site that a mutation body cannot state.

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/storefront"
	"github.com/MemQL/OS/discovery"
)

const (
	maxSettings     = storefront.MaxSettings
	maxSettingValue = storefront.MaxSettingValueLength
	partPrefix      = "app:deployables/"
)

// fieldParts is the part a change to each field of an existing site asks, any
// one of the listed parts being enough. A create asks only the rules in
// siteRequirements: an empty draft is ordinary data, but where places decide. Fields with a rule of
// their own (status, deleted, bundleRef, candidateRef, binding, previewBinding,
// sandboxSettings) and accountId, whose move is judged in both accounts, are
// not listed. "deploy" or "publish": which package a deploy came from.
// "publish": what visitors get, or whose authority the site carries.
var fieldParts = []struct {
	field string
	parts []string
	id    bool // stored canonical and often written bare: compared bare
}{
	{"candidateArtifactId", []string{"deploy", "preview"}, true},
	{"packageId", []string{"deploy", "publish"}, true},
	{"packageDeployableName", []string{"deploy", "publish"}, false},
	{"hostname", []string{"publish"}, false},
	{"kind", []string{"publish"}, false},
	{"resolutionTail", []string{"publish"}, false},
	{"settings", []string{"publish"}, false},
	{"shopperForms", []string{"publish"}, false},
	{"storeSettings", []string{"publish"}, false},
	{"ownerUserId", []string{"publish"}, true},
	{"archivedFrom", []string{"retire"}, false},
}

// guardSite runs on every write to a site, a direct one as well as a named
// mutation: the engine calls it with the row as it will be stored.
func guardSite(ctx context.Context, w *memql.GuardedWrite) error {
	if err := checkPackageStage(ctx, w); err != nil {
		return err
	}
	if err := checkSiteWrite(w.Prior, w.Row(), holdsFor(ctx, w)); err != nil {
		return err
	}
	if err := checkSiteStoreBindings(ctx, w); err != nil {
		return err
	}
	return guardSitePublication(ctx, w)
}

// holdsFor answers whether the writer holds a part in an account. Only the
// instance acting with no person behind it, a synthetic access context such as
// a seed's, holds every part. A writer the engine marks as system is not enough:
// an automation run for a person is one too and keeps that person's parts, and
// a write with no access context is asked like any other.
func holdsFor(ctx context.Context, w *memql.GuardedWrite) func(account, resource string) bool {
	if ac, ok := auth.AccessFromContext(ctx); ok && ac.Synthetic {
		return func(string, string) bool { return true }
	}
	return func(account, resource string) bool {
		return w.OrganizationCapable(account, "execute", resource)
	}
}

// checkSiteWrite refuses a write to a site that breaks a rule on its sandbox
// settings, or whose writer does not hold, in the account the site is in and
// in the one it moves to, a part that each of its changes asks.
func checkSiteWrite(prior, row map[string]any, holds func(account, resource string) bool) error {
	if err := checkSettingsChange(prior, row); err != nil {
		return fmt.Errorf("%w: %v", memql.ErrInvalidArgument, err)
	}
	account, _ := prior["accountId"].(string)
	if account == "" {
		account, _ = row["accountId"].(string)
	}
	accounts := []string{account}
	if target, _ := row["accountId"].(string); target != "" && memql.BareShortId(target) != memql.BareShortId(account) {
		accounts = append(accounts, target)
	}
	for _, req := range siteRequirements(prior, row) {
		resources := make([]string, len(req.parts))
		for i, part := range req.parts {
			resources[i] = partPrefix + part
		}
		for _, acct := range accounts {
			held := false
			for _, resource := range resources {
				held = held || holds(acct, resource)
			}
			if !held {
				return fmt.Errorf("%w: a change of %s requires execute on %s in account %q",
					memql.ErrCapabilityNotHeld, req.field, strings.Join(resources, " or "), acct)
			}
		}
	}
	return nil
}

type requirement struct {
	field string
	parts []string
}

// siteRequirements lists, in a fixed order, the parts the changes of one write
// ask. prior is nil on a create, which asks "deploy" where places decide.
func siteRequirements(prior, row map[string]any) []requirement {
	creating := prior == nil
	changed := func(field string) bool { return !reflect.DeepEqual(prior[field], row[field]) }
	text := func(m map[string]any, field string) string { s, _ := m[field].(string); return s }
	var reqs []requirement
	need := func(field string, parts ...string) { reqs = append(reqs, requirement{field, parts}) }

	if creating && !discovery.NeedsDataRight() {
		need("a new website", "deploy")
	}
	if changed("status") {
		status, old := text(row, "status"), text(prior, "status")
		if status == "live" || (!creating && old != "archived" && (status == "draft" || status == "disabled")) {
			need("status", "publish")
		}
		if !creating && (status == "archived" || old == "archived") {
			need("status", "retire")
		}
	}
	if changed("deleted") && !creating {
		need("deleted", "retire")
	}
	if changed("bundleRef") && (!creating || strings.TrimSpace(text(row, "bundleRef")) != "") {
		if discovery.NeedsDataRight() {
			need("bundleRef", "deploy", "publish")
		} else {
			need("bundleRef", "publish") // it is what visitors get
		}
	}
	if changed("candidateRef") && (!creating || strings.TrimSpace(text(row, "candidateRef")) != "") {
		if changed("bundleRef") && text(row, "candidateRef") == "" {
			need("candidateRef", "preview", "publish") // a promotion
		} else {
			need("candidateRef", "preview")
		}
	}
	for _, field := range []string{"binding", "previewBinding"} {
		was, _ := prior[field].(map[string]any)
		now, _ := row[field].(map[string]any)
		if memql.BareShortId(text(was, "storeId")) != memql.BareShortId(text(now, "storeId")) {
			need(field, "store")
		}
	}
	if changed("sandboxSettings") {
		need("sandboxSettings", "preview")
	}
	if !creating {
		for _, f := range fieldParts {
			moved := changed(f.field)
			if f.id {
				moved = memql.BareShortId(text(prior, f.field)) != memql.BareShortId(text(row, f.field))
			}
			parts := f.parts
			if f.field == "storeSettings" && !discovery.NeedsDataRight() {
				parts = []string{"store"} // as everything else about its stores
			}
			if moved {
				need(f.field, parts...)
			}
		}
	}
	return reqs
}

// Check the public settings fields whenever a write changes them.
func checkSettingsChange(prior, row map[string]any) error {
	for _, name := range []string{"settings", "sandboxSettings"} {
		if !reflect.DeepEqual(prior[name], row[name]) {
			if err := checkSettings(name, row[name]); err != nil {
				return err
			}
		}
	}
	if !reflect.DeepEqual(prior["storeSettings"], row["storeSettings"]) {
		return checkStoreSettings(row["storeSettings"])
	}
	return nil
}

func checkSettings(name string, v any) error {
	if v == nil {
		return nil
	}
	settings, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("%s is %T, not an object", name, v)
	}
	if len(settings) > maxSettings {
		return fmt.Errorf("%s holds %d keys, more than %d", name, len(settings), maxSettings)
	}
	for key, value := range settings {
		if !storefront.ValidSettingKey(key) {
			return fmt.Errorf("invalid settings key %q", key)
		}
		if s, ok := value.(string); !ok || utf8.RuneCountInString(s) > maxSettingValue {
			return fmt.Errorf("settings key %q: its value is not a plain string of at most %d characters", key, maxSettingValue)
		}
	}
	return nil
}
