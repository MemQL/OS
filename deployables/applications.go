package deployables

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/wholesale/decisions"
)

// Contact information is confined to one authorized detail read. Sealed
// fields and their fingerprints are excluded even from that projection.
func (r inventoryReader) applicationReview(ctx context.Context, v *operationPage, account string, s map[string]any, selection, after string) ([]string, error) {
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
		var rows []map[string]any
		if r.applications != nil {
			rows, v.Next, err = r.applications(ctx, account, v.ID, store, after)
		} else {
			rows, err = r.read(ctx, "applicationsForStore", map[string]any{"storeId": store})
		}
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			id, ok := strings.CutPrefix(siteText(row, "id"), prefix)
			if !ok || !inventoryID.MatchString(id) || !belongs(row) {
				return nil, inventoryDenied
			}
			v.Records = append(v.Records, inventoryRecord{id, siteText(row, "companyName"), siteText(row, "submittedAt")})
		}
		if len(rows) == 0 {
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
	events, dates, err := decisions.Read(selection, v.ID, store, account, func(key string) (map[string]any, error) {
		rows, e := r.read(ctx, "applicationDecisionById", map[string]any{"decisionId": key})
		if e != nil || len(rows) > 1 {
			return nil, inventoryDenied
		}
		if len(rows) == 0 {
			return nil, nil
		}
		return rows[0], nil
	})
	if err != nil {
		return nil, err
	}
	state, actions := decisions.Fold(events)
	rev = append(rev, state, rowTime(app, "createdAt").UTC().Format(time.RFC3339Nano))
	v.fact("Decision", state)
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
	for i, event := range events {
		v.fact(map[string]string{"approve": "Approved", "reject": "Rejected", "revoke": "Revoked"}[event], dates[i])
	}
	ac, _ := auth.AccessFromContext(ctx)
	if r.canCreate && ac != nil && !auth.IsClusterOperator(ac.Role) && r.can != nil && r.can(decisions.Part) && s["status"] != "archived" {
		for _, action := range actions {
			label := map[string]string{"approve": "Approve application", "reject": "Reject application", "revoke": "Revoke approval"}[action]
			v.change(app, action, label, siteText(app, "companyName")+" · Record this decision only. No store access or email changes.", "builtin wholesaleRecordDecision", map[string]any{"applicationId": selection, "transition": action})
		}
	}
	return rev, nil
}
