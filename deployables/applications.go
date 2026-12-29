package deployables

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/wholesale/decisions"
)

// merchant says that whoever calls decides on the wholesale applications of a website. account is
// the one that it is in, which not everything that describes a website names.
func (r inventoryReader) merchant(ctx context.Context, account string, site map[string]any) bool {
	ac, _ := auth.AccessFromContext(ctx)
	return r.wholesale && ac != nil && !ac.Synthetic && discovery.ByPlace(func() bool {
		return r.canCreate && !discovery.HelpsRunInstance(ac.Role, account)
	}, func() bool { return true }) && r.can != nil && r.can(decisions.Part) && site["status"] != "archived"
}

var merchantEvents = map[string]struct{ label, recorded, note string }{
	"approve":         {"Approve application", "Approved", "Record approval only. Check buyer access separately."},
	"reject":          {"Reject application", "Rejected", "Record a final rejection."},
	"revoke":          {"Revoke approval", "Revoked", "Record revocation only. Remove access separately and check the store."},
	"grantVerified":   {"Record verified access", "Access verified", "I checked the buyer in the store and confirmed wholesale access."},
	"grantFailed":     {"Record failed setup", "Access setup failed", "Record a failed attempt to enable access. Follow up in the failed checks list."},
	"grantRetry":      {"Reopen access check", "Access check reopened", "Return this application to pending checks. Retry setup separately in the store."},
	"removalVerified": {"Record verified absence", "Absence verified", "I checked the buyer in the store and confirmed wholesale access is absent."},
	"removalFailed":   {"Record failed removal", "Access removal failed", "Access may still be active. Record the failure and follow up in the store."},
	"removalRetry":    {"Reopen removal check", "Removal check reopened", "Return this application to pending checks. Retry removal separately in the store."},
}

// NotShownLabel is the fact that says what a page leaves out for someone who is
// not the store's merchant. The export of a store's record says it on.
const NotShownLabel = "Not shown"

const notShown = "The terms, the MAP policy, the price sheet, the rules, the acceptances and the terms checks are shown only to whoever may decide on the store's applications"

// Contact information is confined to one authorized detail read. Sealed
// fields and their fingerprints are excluded even from that projection.
func (r inventoryReader) applicationReview(ctx context.Context, v *operationPage, account string, s map[string]any, selection, after string) ([]string, error) {
	filtered := v.Section != "applications"
	merchant := r.merchant(ctx, account, s)
	if filtered && !merchant {
		return nil, inventoryDenied
	}
	binding, _ := s["binding"].(map[string]any)
	store := memql.BareShortId(siteText(binding, "storeId"))
	if !inventoryID.MatchString(store) {
		return nil, inventoryDenied
	}
	belongs := func(row map[string]any) bool {
		return row["siteId"] == v.ID && row["accountId"] == account && row["storeId"] == store
	}
	program, err := r.read(ctx, "wholesaleSettingsById", map[string]any{"settingsId": store})
	if err != nil {
		return nil, err
	}
	if len(program) == 0 && selection == "" {
		v.fact("Applications", "No visible program")
		return nil, nil
	}
	if len(program) != 1 || !belongs(program[0]) {
		return nil, inventoryDenied
	}
	rev := []string{store, rowTime(program[0], "createdAt").UTC().Format(time.RFC3339Nano)}
	const prefix = "v1:wholesale:application:"
	if selection == "" {
		if v.Section == "wholesaleWork" {
			return rev, r.wholesaleWork(ctx, v, s, program[0], after)
		}
		if v.Stage != "" {
			return rev, r.applicationStage(ctx, v, account, store, after)
		}
		if !filtered && merchant {
			v.Stage = "all"
		}
		var rows []map[string]any
		if r.applications != nil {
			rows, v.Next, err = r.applications(ctx, account, v.ID, store, after)
		} else {
			rows, err = r.read(ctx, "applicationsForStore", map[string]any{"storeId": store})
		}
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			id, ok := strings.CutPrefix(siteText(row, "id"), prefix)
			if !ok || !inventoryID.MatchString(id) || !belongs(row) {
				return nil, inventoryDenied
			}
			ids = append(ids, id)
		}
		var summary map[string]decisions.Status
		if filtered {
			summary, err = decisions.Page(ids, v.ID, store, account, func(keys []string) ([]map[string]any, error) {
				return r.read(auth.ContextWithInternalOrigin(ctx), "applicationDecisionsByIds", map[string]any{"decisionIds": keys})
			})
			if err != nil {
				return nil, err
			}
		}
		for i, id := range ids {
			row := rows[i]
			note := siteText(row, "submittedAt")
			if filtered {
				state := summary[id]
				if state.Queue != v.Section {
					continue
				}
				note = state.Decision + " · " + state.Access
			}
			v.Records = append(v.Records, inventoryRecord{id, siteText(row, "companyName"), note})
		}
		if filtered && len(v.Records) == 0 {
			v.fact("Buyer access", "No matching checks on this page")
		} else if len(rows) == 0 {
			v.fact("Applications", "No submissions for this website")
		}
		return rev, nil
	}
	if !inventoryID.MatchString(selection) {
		return nil, inventoryDenied
	}
	rows, err := r.read(ctx, "applicationById", map[string]any{"applicationId": selection})
	if err != nil || len(rows) != 1 || !belongs(rows[0]) || rows[0]["id"] != prefix+selection {
		return nil, inventoryDenied
	}
	app := rows[0]
	checked := map[string]string{} // what a worker adds to its own entries
	events, dates, err := decisions.Read(selection, v.ID, store, account, func(key string) (map[string]any, error) {
		rows, e := r.read(ctx, "applicationDecisionById", map[string]any{"decisionId": key})
		if e != nil || len(rows) > 1 {
			return nil, inventoryDenied
		}
		if len(rows) == 0 {
			return nil, nil
		}
		if by := siteText(rows[0], "decidedBy"); by == decisions.Worker {
			checked[key] = " · Done by the store's worker"
			if why := siteText(rows[0], "reason"); why != "" {
				checked[key] += " · " + why
			}
		}
		return rows[0], nil
	})
	if err != nil {
		return nil, err
	}
	state := decisions.Assess(events)
	if filtered && v.Section != "wholesaleWork" && state.Queue != v.Section {
		return nil, inventoryDenied
	}
	rev = append(rev, rowTime(app, "createdAt").UTC().Format(time.RFC3339Nano))
	rev = append(rev, events...)
	v.fact("Decision", state.Decision)
	v.fact("Buyer access", state.Access)
	v.fact("Business", siteText(app, "companyName"))
	v.fact("Applied", siteText(app, "submittedAt"))
	v.fact("Contact", siteText(app, "applicantName"))
	v.fact("Email (unverified)", siteText(app, "applicantEmail"))
	details, _ := app["details"].(map[string]any)
	fields, _ := program[0]["applicationFields"].([]any)
	sealed, _ := app["sealedFingerprints"].(map[string]any)
	for _, field := range fields {
		f, _ := field.(map[string]any)
		key := siteText(f, "name")
		if !publicSetting.MatchString(key) {
			continue
		}
		if _, secret := sealed[key]; secret || f["sealed"] == true {
			continue
		}
		switch val := details[key].(type) {
		case string, float64, bool:
			v.fact(key, fmt.Sprint(val))
		}
	}
	// Preserve every merchant decision and the latest eight checks. The
	// append-only log remains complete even after repeated manual retries.
	cut := false
	for i, event := range events {
		if i < len(events)-8 && event != "approve" && event != "reject" && event != "revoke" {
			cut = true
			continue
		}
		v.fact(merchantEvents[event].recorded, dates[i]+checked[decisions.Key(selection, i)])
	}
	if cut {
		v.fact("Earlier checks not shown", "Every decision and the latest eight checks are shown. All are kept.")
	}
	if merchant {
		position := decisions.Key(selection, len(events))
		policy, programRevision, err := r.wholesaleProgram(ctx, v, s, program[0], app, selection, state.Decision, position)
		if err != nil {
			return nil, err
		}
		policy.Access = state
		v.wholesaleTasks(app, policy, programRevision)
		if v.Section == "wholesaleWork" {
			_, task := wholesaleTask(state, policy)
			if task == "" {
				return nil, inventoryDenied
			}
			v.fact("Next step", task)
		}
		rev = append(rev, programRevision)
		for _, action := range state.Actions {
			if action == "approve" && policy.Waiting() {
				continue
			}
			event := merchantEvents[action]
			note := siteText(app, "companyName") + " · " + event.note + " No store access or email changes."
			v.change(app, action, event.label, note, "builtin wholesaleRecordDecision", map[string]any{"applicationId": selection, "transition": action, "expectedPosition": position, "programRevision": programRevision})
		}
	} else {
		v.fact(NotShownLabel, notShown)
	}
	return rev, nil
}
