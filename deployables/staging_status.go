package deployables

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/pipelines"
)

var builtVersion = regexp.MustCompile("^v[0-9a-f]{64}$")

// All files are durable before staging starts. Preserve the expected
// content version on a refusal, without emitting a candidate or production
// reference. Only a successful write may claim a placement.
func failedStages(done []map[string]any, stages []siteStage, account string, accessChanged bool) []map[string]any {
	if len(stages) < 2 || len(stages) > 8 || len(done) >= len(stages) || account == "" {
		return done
	}
	for _, s := range stages {
		if !s.archived && (!s.reviewed || s.skip || s.account != account) {
			return done
		}
	}
	first := len(done)
	for i, s := range stages[first:] {
		if s.archived {
			done = append(done, s.leftOut())
			continue
		}
		code, note := "stage_not_attempted", "An earlier destination stopped this attempt."
		if i == 0 {
			if accessChanged {
				code, note = "stage_access_changed", "Access changed before the candidate write."
			} else {
				code, note = "stage_unconfirmed", "The candidate write could not be confirmed."
			}
		}
		done = append(done, map[string]any{
			"name": s.plan.Name, "siteId": s.siteID, "hostname": s.hostname, "version": path.Base(strings.TrimSuffix(s.ref, "/")),
			"refusal": packages.Problem{Code: code, Scope: s.plan.Name, Message: note},
		})
	}
	return done
}

// Compare the immutable files, not just the source SHA. A matching version
// does not prove that this attempt wrote it. Another build can be identical.
func (r inventoryReader) stagingStatus(ctx context.Context, account string, v *operationPage, site, source, run map[string]any) []string {
	report, _ := run["report"].(map[string]any)
	plans, _ := report["deployables"].([]any)
	state := siteText(run, "status")
	if len(plans) < 2 || len(plans) > 8 || (state != "failed" && state != "succeeded") {
		return nil
	}
	if phase := pipelines.FailedPhase(run); state == "failed" && phase != "publish" && phase != "record" {
		return nil
	}
	stages, _ := r.packageDestinations(ctx, account, site, source, run, false)
	outcomes, _ := run["deployables"].([]any)
	if len(stages) != len(plans) || siteText(report, "sourceVersion") == "" || len(outcomes) > len(stages) {
		v.fact("Candidate check", "Cannot verify every destination against this revision. Recheck the package and access before staging.")
		return nil
	}
	notes := make([]string, len(stages))
	var rev []string
	matches, unknown, compared := 0, 0, 0
	for i, s := range stages {
		rev = append(rev, reviewedSite(s.prior))
		if i < len(outcomes) {
			result, _ := outcomes[i].(map[string]any)
			if reason, _ := result["refusal"].(map[string]any); reason["code"] == leftInTheArchive && result["name"] == s.plan.Name {
				notes[i] = "It was archived, so it was left out."
				continue
			}
		}
		if s.archived {
			notes[i] = "Its website is archived now."
			continue
		}
		compared++
		if i >= len(outcomes) {
			notes[i] = "No recorded outcome. The intended version is unknown."
			unknown++
			continue
		}
		result, _ := outcomes[i].(map[string]any)
		note, match, ok := compareStage(s, result)
		if !ok {
			v.fact("Candidate check", "A recorded destination or version could not be verified. Recheck the package before staging.")
			return nil
		}
		notes[i] = note
		if match {
			matches++
		}
	}
	v.fact("Candidate check", fmt.Sprintf("%d of %d sandboxes match this revision’s built files. %d unverified.", matches, compared, unknown))
	for i, s := range stages {
		label := s.plan.Name
		if s.hostname != "" {
			label += " · " + s.hostname
		}
		v.fact(label, notes[i])
	}
	if state == "failed" {
		v.fact("Recovery", "Inspect each sandbox in Production and sandbox before publishing. Review the failed phase and any changed access. Staging the entire package again can replace matching candidates.")
	}
	return rev
}

func compareStage(s siteStage, result map[string]any) (note string, match, ok bool) {
	if siteText(result, "name") != s.plan.Name || siteText(result, "siteId") != s.siteID || siteText(result, "hostname") != s.hostname || result["bundleRef"] != nil {
		return "", false, false
	}
	expected := siteText(result, "version")
	if !builtVersion.MatchString(expected) {
		return "", false, false
	}
	target := "sites/" + strings.TrimPrefix(s.siteID, sites.SiteConcept+":") + "/" + expected + "/"
	if result["refusal"] != nil {
		reason, _ := result["refusal"].(map[string]any)
		note = map[string]string{"stage_unconfirmed": "Write unconfirmed.", "stage_access_changed": "Access changed before staging.", "stage_not_attempted": "Not attempted."}[siteText(reason, "code")]
		if note == "" || result["candidateRef"] != nil {
			return "", false, false
		}
	} else {
		if prior, valid := sites.BundlePrefix(s.siteID, siteText(result, "candidateRef")); !valid || prior != target {
			return "", false, false
		}
		note = "Staged during this attempt."
	}
	sandbox, production := siteText(s.prior, "candidateRef"), siteText(s.prior, "bundleRef")
	if sandbox == "" {
		note += " No sandbox candidate."
	} else {
		current, valid := sites.BundlePrefix(s.siteID, sandbox)
		if !valid {
			return "", false, false
		}
		match = current == target
		note += map[bool]string{true: " Sandbox matches.", false: " Sandbox differs."}[match]
	}
	if production == "" {
		note += " No production bundle."
	} else {
		current, valid := sites.BundlePrefix(s.siteID, production)
		if !valid {
			return "", false, false
		}
		note += map[bool]string{true: " Production bundle matches.", false: " Production bundle differs."}[current == target]
	}
	return note, match, true
}
