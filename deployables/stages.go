package deployables

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/sites"
)

type siteStage struct {
	placeServingStore              bool
	plan                           packages.DeployableReport
	siteID, hostname, account, ref string
	prior, binding, previewBinding map[string]any
	note                           string
	skip, reviewed                 bool
	archived                       bool // its website is in the archive, so it is skipped
}

// leftOut is what a run says of an archived website that it left out. It names no website, only
// what the manifest calls it: a later look for what a run staged must not find this one.
func (s siteStage) leftOut() map[string]any {
	return map[string]any{"name": s.plan.Name, "refusal": packages.Problem{Code: leftInTheArchive, Scope: s.plan.Name, Message: "Its website is archived, so it was left out."}}
}

const leftInTheArchive = "deployable_archived"

func sameSiteID(a, b string) bool {
	return a != "" && b != "" && memql.BareShortId(a) == memql.BareShortId(b)
}

func prepareStages(pkg, defaultAccount, domain string, automatic bool, plans []packages.DeployableReport, placements map[string]any, existing []map[string]any, allow func(string, string) bool) ([]siteStage, error) {
	byName := map[string]map[string]any{}
	for _, row := range existing {
		if !sameSiteID(siteText(row, "packageId"), pkg) {
			continue
		}
		name := siteText(row, "packageDeployableName")
		if byName[name] != nil {
			return nil, fmt.Errorf("multiple sites for deployable %q", name)
		}
		byName[name] = row
	}
	seen, hosts := map[string]bool{}, map[string]bool{}
	archived := "" // the first that is left out for that, and not because somebody asked for it
	stages := make([]siteStage, 0, len(plans))
	for _, plan := range plans {
		if seen[plan.Name] {
			return nil, fmt.Errorf("duplicate deployable %q", plan.Name)
		}
		seen[plan.Name] = true
		placement, ok := placements[plan.Name].(map[string]any)
		if _, present := placements[plan.Name]; present && !ok {
			return nil, errors.New("placement must be an object")
		}
		for k, v := range placement {
			switch k {
			case "skip":
				if _, ok := v.(bool); !ok {
					return nil, errors.New("placement skip must be boolean")
				}
			case "hostname", "accountId", "reviewedSite":
				if s, ok := v.(string); !ok || s == "" {
					return nil, fmt.Errorf("invalid placement %s", k)
				}
			case "target":
				if v != "candidate" {
					return nil, errors.New("deployment only stages candidates")
				}
			default:
				return nil, fmt.Errorf("unknown placement field %q", k)
			}
		}
		s := siteStage{plan: plan, prior: byName[plan.Name], account: defaultAccount}
		s.skip, _ = placement["skip"].(bool)
		if expected, ok := placement["reviewedSite"].(string); ok {
			matches := s.prior != nil && reviewedSite(s.prior) == expected
			if expected == "absent" {
				// A package discovered before its first site may only create a
				// private draft. It cannot replace a site added during review.
				matches = s.prior == nil && !automatic && placement["target"] == "candidate" &&
					placement["accountId"] == defaultAccount && siteText(placement, "hostname") != ""
			}
			if s.skip || !matches {
				return nil, errors.New("reviewed destination changed")
			}
			s.reviewed = true
		}
		// An archived website is left out, and stops none of the others.
		if s.archived = siteText(s.prior, "status") == "archived"; s.archived {
			if s.reviewed {
				return nil, errors.New("reviewed destination changed")
			}
			if !s.skip && archived == "" {
				archived = plan.Name
			}
			s.skip = true
		}
		if s.skip {
			stages = append(stages, s)
			continue
		}
		host, acct := siteText(placement, "hostname"), siteText(placement, "accountId")
		if s.prior != nil {
			s.siteID = siteText(s.prior, "id")
			s.hostname = siteText(s.prior, "hostname")
			s.account = siteText(s.prior, "accountId")
			if s.siteID == "" || siteText(s.prior, "kind") != plan.Kind || host != "" && host != s.hostname || acct != "" && !sameSiteID(acct, s.account) {
				return nil, fmt.Errorf("placement does not match existing site for %q", plan.Name)
			}
		} else {
			s.placeServingStore = !s.reviewed && !automatic && plan.Kind == packages.KindStorefront
			if acct != "" {
				s.account = acct
			}
			s.hostname = host
			if host == "" && plan.Deployment != nil && plan.Deployment.Slug != "" {
				s.hostname = plan.Deployment.Slug + "." + domain
			}
			// A caller may be unable to see a site from another account. The same
			// package/deployable still addresses that row, whose guard refuses a
			// create over an existing site and never discloses where it lives.
			key := sha256.Sum256([]byte(memql.BareShortId(pkg) + "\x00" + plan.Name))
			s.siteID = fmt.Sprintf("%s:pkg-%x", sites.SiteConcept, key)
		}
		if err := validateGeneratedHost(s.hostname, domain); err != nil {
			return nil, fmt.Errorf("placement for %q: %w", plan.Name, err)
		}
		if hosts[s.hostname] {
			return nil, fmt.Errorf("duplicate site hostname %q", s.hostname)
		}
		hosts[s.hostname] = true
		if s.account == "" || !allow(s.account, "deploy") || !allow(s.account, "preview") {
			return nil, fmt.Errorf("%w: staging %q requires deploy and preview in its account", memql.ErrCapabilityNotHeld, plan.Name)
		}
		stages = append(stages, s)
	}
	for name := range placements {
		if !seen[name] {
			return nil, fmt.Errorf("unknown deployable placement %q", name)
		}
	}
	if archived != "" && !slices.ContainsFunc(stages, func(s siteStage) bool { return !s.skip }) {
		return nil, fmt.Errorf("placement does not match existing site for %q", archived)
	}
	return stages, nil
}

type stageExpectation struct{}

func withStageExpectation(ctx context.Context, prior map[string]any) context.Context {
	return context.WithValue(ctx, stageExpectation{}, prior)
}
func checkStageExpectation(ctx context.Context, row map[string]any) error {
	prior, ok := ctx.Value(stageExpectation{}).(map[string]any)
	if !ok {
		return nil
	}
	if (prior == nil) != (row == nil) {
		return errors.New("site placement changed during deployment")
	}
	for _, k := range []string{"packageId", "accountId", "ownerUserId"} {
		if memql.BareShortId(siteText(prior, k)) != memql.BareShortId(siteText(row, k)) {
			return fmt.Errorf("site %s changed during deployment", k)
		}
	}
	for _, k := range []string{"packageDeployableName", "hostname", "kind", "status", "bundleRef", "candidateRef"} {
		if siteText(prior, k) != siteText(row, k) {
			return fmt.Errorf("site %s changed during deployment", k)
		}
	}
	for _, k := range []string{"binding", "previewBinding"} {
		if !reflect.DeepEqual(prior[k], row[k]) {
			return fmt.Errorf("site %s changed during deployment", k)
		}
	}
	return nil
}

func addReleaseAsset(files map[string][]byte, path string, data []byte) error {
	if !fs.ValidPath(path) || path == "." || strings.ContainsAny(path, "\\\x00") {
		return fmt.Errorf("%w: invalid asset path", packages.ErrUnbuildable)
	}
	for name := range files {
		if path == name || strings.HasPrefix(path, name+"/") || strings.HasPrefix(name, path+"/") {
			return fmt.Errorf("%w: release asset conflicts with build file %q", packages.ErrUnbuildable, name)
		}
	}
	files[path] = data
	return nil
}

func checkPackageOrigin(ctx context.Context, mutation string, prior, row map[string]any) error {
	if memql.BareShortId(siteText(prior, "packageId")) == memql.BareShortId(siteText(row, "packageId")) && siteText(prior, "packageDeployableName") == siteText(row, "packageDeployableName") {
		return nil
	}
	if (mutation == "stagePackageSite" || mutation == "recordSitePackageOrigin") && auth.OriginFromContext(ctx).IsInternal() {
		return nil
	}
	return fmt.Errorf("%w: site package attribution is recorded by the deployment", memql.ErrCapabilityNotHeld)
}

func checkPackageStage(ctx context.Context, w *memql.GuardedWrite) error {
	if err := checkStageExpectation(ctx, w.Prior); err != nil {
		return err
	}
	return checkPackageOrigin(ctx, w.Mutation, w.Prior, w.Row())
}

// When staging a previously reviewed destination, if it disappears,
// do not fall through to initial site creation with the manifest defaults.
func reviewedSite(site map[string]any) string {
	at := rowTime(site, "createdAt")
	id := siteText(site, "id")
	if id == "" || at.IsZero() {
		return ""
	}
	return id + "@" + at.UTC().Format(time.RFC3339Nano)
}
