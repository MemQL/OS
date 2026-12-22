package deploycmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/MemQL/OS/wholesale/fields"
)

// wholesaleStoreType is the canonical prefix of a store id; the wholesale
// app holds store ids bare.
const wholesaleStoreType = "v1:deployables:store:"

// applicationType is the canonical prefix of an application id, and
// noticeSuffix what follows it in the id of the application's notice.
const (
	applicationType = "v1:wholesale:application:"
	noticeSuffix    = "-received"
)

// MaxApplications is the most applications one listing shows: one page of the
// store's applications, less the row that says more follow.
const MaxApplications = 50

// WholesaleSettingsInput opens or closes a store's wholesale applications
// through the site the store's program belongs to. Fields, when not nil, are
// the fields the store's application declares beyond its own, in their stored
// form, and replace the declared ones; nil keeps them. Team, when not nil, is
// where the store's team is told of its applications; nil keeps that too.
type WholesaleSettingsInput struct {
	SiteID, StoreID string
	Open            bool
	Fields          []map[string]any
	Team            *WholesaleTeam
}

// WholesaleTeam is the address a store's team is told of each new application
// at, and the id of the sender its notices go out as. Both empty tell nobody.
type WholesaleTeam struct{ Email, SenderID string }

// WholesaleSettings sets a store up through the settings builtin, then reports
// the store's settings as the instance holds them once the write is done:
// read back, not asked for.
func WholesaleSettings(ctx context.Context, c Call, in WholesaleSettingsInput) (map[string]any, error) {
	sid := normalizeID(siteType, in.SiteID)
	if sid == "" {
		return nil, errors.New("expected a site ID")
	}
	store := bareStore(in.StoreID)
	if store == "" {
		return nil, errors.New("expected a store ID")
	}
	args := map[string]any{"siteId": sid, "storeId": store, "applicationsOpen": in.Open}
	if in.Fields != nil {
		args["fields"] = in.Fields
	}
	if in.Team != nil {
		args["teamEmail"], args["teamSenderId"] = in.Team.Email, in.Team.SenderID
	}
	if _, err := c(ctx, "builtin wholesaleSetSettings", args); err != nil {
		return nil, err
	}
	row, err := single(ctx, c, "query wholesaleSettingsById", map[string]any{"settingsId": store})
	if err != nil {
		return nil, err
	}
	if id := strings.TrimPrefix(col(row, "id"), "v1:wholesale:wholesaleSettings:"); id != store {
		return nil, errors.New("the settings read back are not this store's")
	}
	decl, err := fields.Parse(row["applicationFields"])
	if err != nil {
		return nil, fmt.Errorf("the settings read back hold fields that cannot be read: %w", err)
	}
	return map[string]any{
		"settingsId":       store,
		"storeId":          col(row, "storeId"),
		"siteId":           col(row, "siteId"),
		"accountId":        col(row, "accountId"),
		"applicationsOpen": row["applicationsOpen"] == true,
		"fields":           fields.Values(decl),
		"teamEmail":        col(row, "teamEmail"),
		"teamSenderId":     col(row, "teamSenderId"),
	}, nil
}

// WholesaleApplications lists a store's applications through a site that
// serves it, the newest first: the first limit of one page, and whether the
// store holds more. Each shows its details, the fingerprints of its sealed
// fields and what became of its notice; a sealed value is never read.
func WholesaleApplications(ctx context.Context, c Call, siteID, storeID string, limit int) (map[string]any, error) {
	sid := normalizeID(siteType, siteID)
	if sid == "" {
		return nil, errors.New("expected a site ID")
	}
	store := bareStore(storeID)
	if store == "" {
		return nil, errors.New("expected a store ID")
	}
	if limit < 1 || limit > MaxApplications {
		return nil, fmt.Errorf("expected a limit from 1 to %d", MaxApplications)
	}
	site, err := single(ctx, c, "query siteById", map[string]any{"siteId": sid})
	if err != nil {
		return nil, err
	}
	if normalizeID(siteType, col(site, "id")) != sid {
		return nil, errors.New("the site read back is not the one named")
	}
	if !servesStore(site, store) {
		return nil, errors.New("the site does not serve that store")
	}
	rows, err := c(ctx, "query applicationsForStore", map[string]any{"storeId": store})
	if err != nil {
		return nil, err
	}
	// The notices are in the order of their applications, so one page of them
	// holds every one of this page's.
	told, err := c(ctx, "query applicationNoticesForStore", map[string]any{"storeId": store})
	if err != nil {
		return nil, err
	}
	notices := map[string]map[string]any{}
	for _, row := range told {
		notices[col(row, "applicationId")] = row
	}
	listed := make([]map[string]any, 0, min(len(rows), limit))
	for _, row := range rows[:min(len(rows), limit)] {
		listed = append(listed, listedApplication(row, notices[strings.TrimPrefix(col(row, "id"), applicationType)]))
	}
	return map[string]any{
		"siteId":       strings.TrimPrefix(sid, siteType),
		"storeId":      store,
		"applications": listed,
		"more":         len(rows) > limit,
	}, nil
}

// WholesaleApplication shows one application, its notice and its store. With
// reveal, it also reveals that one sealed field through the reveal builtin,
// which records who asked.
func WholesaleApplication(ctx context.Context, c Call, applicationID, reveal string) (map[string]any, error) {
	id := strings.TrimPrefix(normalizeID(applicationType, applicationID), applicationType)
	if id == "" {
		return nil, errors.New("expected an application ID")
	}
	row, err := single(ctx, c, "query applicationById", map[string]any{"applicationId": id})
	if err != nil {
		return nil, err
	}
	if strings.TrimPrefix(col(row, "id"), applicationType) != id {
		return nil, errors.New("the application read back is not the one named")
	}
	told, err := c(ctx, "query applicationNoticeById", map[string]any{"noticeId": id + noticeSuffix})
	if err != nil {
		return nil, err
	}
	var notice map[string]any
	if len(told) > 0 {
		notice = told[0]
	}
	out := listedApplication(row, notice)
	out["storeId"] = col(row, "storeId")
	if reveal == "" {
		return out, nil
	}
	revealed, err := single(ctx, c, "builtin wholesaleRevealApplicationField", map[string]any{"applicationId": id, "field": reveal})
	if err != nil {
		return nil, err
	}
	value, ok := revealed["value"].(string)
	if !ok || col(revealed, "field") != reveal || strings.TrimPrefix(col(revealed, "applicationId"), applicationType) != id {
		return nil, errors.New("the reveal answered for another field or application")
	}
	out["revealed"] = map[string]any{"field": reveal, "value": value}
	return out, nil
}

// listedApplication is what a listing shows of an application: never its
// sealed values, only their fingerprints, and what became of the notice to the
// store's team, empty when there is none.
func listedApplication(row, notice map[string]any) map[string]any {
	out := map[string]any{"applicationId": strings.TrimPrefix(col(row, "id"), applicationType)}
	for _, field := range []string{"submittedAt", "siteId", "source", "companyName", "applicantName", "applicantEmail"} {
		out[field] = col(row, field)
	}
	out["details"] = objectOf(row["details"])
	out["sealed"] = objectOf(row["sealedFingerprints"])
	told := map[string]any{}
	if notice != nil {
		for _, field := range []string{"status", "reason", "statusAt", "sentAt"} {
			told[field] = col(notice, field)
		}
	}
	out["notice"] = told
	return out
}

// objectOf is v as an object, empty for none.
func objectOf(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

// bareStore is a store id without its prefix, or "" for one that is not an
// id.
func bareStore(id string) string {
	return strings.TrimPrefix(normalizeID(wholesaleStoreType, id), wholesaleStoreType)
}

// servesStore reports whether a site's serving or preview binding names the
// bare store.
func servesStore(site map[string]any, store string) bool {
	for _, key := range []string{"binding", "previewBinding"} {
		binding, _ := site[key].(map[string]any)
		if bound, _ := binding["storeId"].(string); bound != "" && strings.TrimPrefix(bound, wholesaleStoreType) == store {
			return true
		}
	}
	return false
}
