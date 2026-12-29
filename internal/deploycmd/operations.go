// Package deploycmd drives reviewed deployments through public SDK operations.
package deploycmd

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Call uses a qualified SDK operation such as "query siteById". The transport
// returns caller-visible rows and public errors only. A query answers its first
// page; asked as "pages templatesForAccount" it answers every one.
type Call func(context.Context, string, map[string]any) ([]map[string]any, error)

type Placement struct{ Deployable, Hostname string }

const (
	packageType = "v1:deployables:package:"
	runType     = "v1:deployables:packageDeployment:"
	siteType    = "v1:deployables:site:"
)

func col(row map[string]any, k string) string { v, _ := row[k].(string); return v }
func normalizeID(kind, id string) string {
	bare := strings.TrimPrefix(id, kind)
	if bare == "" || strings.ContainsAny(bare, ":/\\") || strings.TrimSpace(bare) != bare {
		return ""
	}
	return kind + bare
}
func records(v any) []map[string]any {
	switch a := v.(type) {
	case []map[string]any:
		return a
	case []any:
		result := make([]map[string]any, 0, len(a))
		for _, e := range a {
			if r, ok := e.(map[string]any); ok {
				result = append(result, r)
			}
		}
		return result
	}
	return nil
}
func single(ctx context.Context, c Call, op string, args map[string]any) (map[string]any, error) {
	rows, err := c(ctx, op, args)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 || rows[0] == nil {
		return nil, errors.New("expected one visible result")
	}
	return rows[0], nil
}

func Credential(ctx context.Context, c Call, label, token string) (map[string]any, error) {
	if strings.TrimSpace(label) == "" || strings.TrimSpace(token) == "" {
		return nil, errors.New("source credential label and token are required")
	}
	row, err := single(ctx, c, "builtin sourceCredentialCreate", map[string]any{"host": "github.com", "label": label, "token": token})
	if err != nil {
		return nil, err
	}
	if col(row, "credentialId") == "" {
		return nil, errors.New("source credential ID missing")
	}
	return map[string]any{"credentialId": row["credentialId"]}, nil
}

const credentialType = "v1:pipelines:sourceCredential:"

// CredentialRevoke revokes a source credential by the id that Credential
// printed: the caller's own, or anyone's for a cluster owner. Revocation is
// one-way: every later fetch and poll with the credential is refused, and the
// row stays.
func CredentialRevoke(ctx context.Context, c Call, id string) (map[string]any, error) {
	id = normalizeID(credentialType, id)
	if id == "" {
		return nil, errors.New("expected a source credential ID")
	}
	row, err := single(ctx, c, "builtin sourceCredentialRevoke", map[string]any{"credentialId": id})
	if err != nil {
		return nil, err
	}
	if normalizeID(credentialType, col(row, "credentialId")) != id || col(row, "status") != "revoked" {
		return nil, errors.New("the instance did not confirm revoking this credential")
	}
	return map[string]any{"credentialId": id, "status": "revoked"}, nil
}

var repoPart = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// Source registration accepts the public repository URL. Authentication is the
// separate credential's job, including when a repository is private.
func validateRepo(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return "", errors.New("expected a clean HTTPS GitHub repository URL")
	}
	parts := strings.Split(strings.Trim(strings.TrimSuffix(u.Path, ".git"), "/"), "/")
	if len(parts) != 2 {
		return "", errors.New("expected an owner and repository")
	}
	for _, p := range parts {
		if !repoPart.MatchString(p) || p == "." || p == ".." {
			return "", errors.New("invalid repository name")
		}
	}
	return "https://github.com/" + strings.Join(parts, "/"), nil
}

func Register(ctx context.Context, c Call, packageID, accountID, repoURL, repoRef, credentialID string) (map[string]any, error) {
	pid := normalizeID(packageType, packageID)
	repository, err := validateRepo(repoURL)
	if err != nil {
		return nil, err
	}
	if pid == "" || normalizeID("v1:accounts:account:", accountID) == "" {
		return nil, errors.New("valid package and account IDs are required")
	}
	if credentialID != "" && normalizeID("v1:pipelines:sourceCredential:", credentialID) == "" {
		return nil, errors.New("invalid credential ID")
	}
	args := map[string]any{"packageId": pid, "accountId": accountID, "repoUrl": repository, "repoRef": repoRef}
	if credentialID != "" {
		args["credentialId"] = credentialID
	}
	row, err := single(ctx, c, "builtin packageRegisterSource", args)
	if err != nil {
		return nil, err
	}
	if normalizeID(packageType, col(row, "packageId")) != pid || col(row, "status") != "active" {
		return nil, errors.New("invalid source registration receipt")
	}
	return map[string]any{"packageId": pid, "status": "active"}, nil
}

func readRun(ctx context.Context, c Call, packageID, runID string) (map[string]any, error) {
	rid := normalizeID(runType, runID)
	pid := normalizeID(packageType, packageID)
	if rid == "" || pid == "" {
		return nil, errors.New("valid package and deployment IDs are required")
	}
	row, err := single(ctx, c, "query packageDeploymentById", map[string]any{"deploymentId": rid})
	if err != nil {
		return nil, err
	}
	if normalizeID(runType, col(row, "id")) != rid || normalizeID(packageType, col(row, "packageId")) != pid {
		return nil, errors.New("deployment does not belong to this package")
	}
	return row, nil
}

func Analyze(ctx context.Context, c Call, packageID string) (map[string]any, error) {
	pid := normalizeID(packageType, packageID)
	if pid == "" {
		return nil, errors.New("valid package ID is required")
	}
	args := map[string]any{"packageId": pid}
	history, err := c(ctx, "query packageDeployments", args)
	if err != nil {
		return nil, err
	}
	for _, row := range history {
		if normalizeID(packageType, col(row, "packageId")) == pid && col(row, "status") == "awaiting_confirm" {
			return reviewWithSites(ctx, c, row)
		}
	}
	row, err := single(ctx, c, "builtin packageDeploy", args)
	if err != nil {
		return nil, err
	}
	if col(row, "status") != "awaiting_confirm" {
		return nil, errors.New("deployment did not park for review")
	}
	run, err := readRun(ctx, c, pid, col(row, "deploymentId"))
	if err != nil {
		return nil, err
	}
	return reviewWithSites(ctx, c, run)
}

// A redeployment keeps its site's address even when the manifest declares a
// different slug. Show the actual existing destination alongside that declaration.
func reviewWithSites(ctx context.Context, c Call, run map[string]any) (map[string]any, error) {
	plan, err := reviewed(run)
	if err != nil {
		return nil, err
	}
	rows, err := c(ctx, "query sitesForPackage", map[string]any{"packageId": run["packageId"]})
	if err != nil {
		return nil, err
	}
	byName := map[string]map[string]any{}
	for _, row := range rows {
		if normalizeID(packageType, col(row, "packageId")) != normalizeID(packageType, col(run, "packageId")) {
			return nil, errors.New("unexpected site placement")
		}
		name := col(row, "packageDeployableName")
		if byName[name] != nil {
			return nil, errors.New("multiple sites for one deployable")
		}
		byName[name] = row
	}
	for _, d := range records(plan["deployables"]) {
		if existing := byName[col(d, "name")]; existing != nil {
			d["siteId"] = col(existing, "id")
			d["hostname"] = col(existing, "hostname")
			d["accountId"] = col(existing, "accountId")
		}
	}
	return plan, nil
}

// Commands with arbitrary arguments may embed a literal secret. Their digest
// identifies the exact command for review in the reported source revision.
var routineCommand = regexp.MustCompile(`^(npm ci && npm run build|npm run build|npm ci|yarn build|pnpm build|make build|(?:sh|bash) (?:\./)?[a-zA-Z0-9_./-]+\.sh)$`)

func reviewed(run map[string]any) (map[string]any, error) {
	report, _ := run["report"].(map[string]any)
	version := col(run, "sourceVersion")
	if col(run, "status") != "awaiting_confirm" || col(run, "id") == "" || version == "" || col(report, "sourceVersion") != version {
		return nil, errors.New("reviewed snapshot is unavailable")
	}
	result := baseRun(run)
	result["ok"] = report["ok"] == true
	var plan []map[string]any
	for _, d := range records(report["deployables"]) {
		item := map[string]any{"name": col(d, "name"), "kind": col(d, "kind"), "path": col(d, "path"), "output": col(d, "output"), "prebuilt": d["prebuilt"] == true}
		command := col(d, "command")
		if routineCommand.MatchString(command) {
			item["command"] = command
		} else if command != "" {
			item["commandSHA256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(command)))
		}
		if deployment, ok := d["deployment"].(map[string]any); ok {
			item["slug"] = col(deployment, "slug")
			if domains, ok := deployment["domains"].([]any); ok {
				names := []string{}
				for _, v := range domains {
					if domain, ok := v.(string); ok {
						names = append(names, domain)
					}
				}
				item["domains"] = names
			}
		}
		if binding, ok := d["binding"].(map[string]any); ok {
			item["store"] = col(binding, "store")
		}
		if testing, ok := d["testing"].(map[string]any); ok {
			if binding, ok := testing["binding"].(map[string]any); ok {
				item["previewStore"] = col(binding, "store")
			}
		}
		if tail := col(d, "resolutionTail"); tail != "" {
			item["resolutionTail"] = tail
		}
		var assets []map[string]any
		for _, asset := range records(d["assets"]) {
			assets = append(assets, map[string]any{"path": col(asset, "path"), "sha256": col(asset, "sha256")})
		}
		if len(assets) > 0 {
			item["assets"] = assets
		}
		plan = append(plan, item)
	}
	result["deployables"] = plan
	var issues []string
	for _, p := range records(report["problems"]) {
		if code := col(p, "code"); code != "" {
			issues = append(issues, code)
		}
	}
	if len(issues) > 0 {
		result["problemCodes"] = issues
	}
	return result, nil
}
func baseRun(run map[string]any) map[string]any {
	return map[string]any{"packageId": col(run, "packageId"), "deploymentId": col(run, "id"), "sourceVersion": col(run, "sourceVersion"), "status": col(run, "status")}
}

func Confirm(ctx context.Context, c Call, packageID, runID string, placement *Placement) (map[string]any, error) {
	run, err := readRun(ctx, c, packageID, runID)
	if err != nil {
		return nil, err
	}
	if col(run, "status") == "awaiting_confirm" {
		review, err := reviewed(run)
		if err != nil {
			return nil, err
		}
		if review["ok"] != true {
			return nil, errors.New("analysis did not produce a valid plan")
		}
		args := map[string]any{"packageId": run["packageId"], "deploymentId": run["id"], "confirm": true}
		if placement != nil {
			if placement.Hostname == "" || !hasName(records(review["deployables"]), placement.Deployable) {
				return nil, errors.New("placement must name a reviewed deployable and hostname")
			}
			args["placements"] = map[string]any{placement.Deployable: map[string]any{"hostname": placement.Hostname}}
		}
		if _, err = c(ctx, "builtin packageDeploy", args); err != nil {
			return nil, err
		}
		run, err = readRun(ctx, c, packageID, runID)
		if err != nil {
			return nil, err
		}
	}
	if col(run, "status") != "succeeded" {
		return nil, errors.New("deployment is neither awaiting confirmation nor succeeded")
	}
	result := baseRun(run)
	outcomes := []map[string]any{}
	matched := false
	for _, d := range records(run["deployables"]) {
		out := map[string]any{"name": col(d, "name"), "siteId": col(d, "siteId"), "hostname": col(d, "hostname"), "candidateRef": col(d, "candidateRef")}
		if note, ok := d["refusal"].(map[string]any); ok {
			out["refusalCode"] = col(note, "code")
		}
		if placement != nil && col(d, "name") == placement.Deployable && col(d, "hostname") == placement.Hostname && col(d, "candidateRef") != "" {
			matched = true
		}
		outcomes = append(outcomes, out)
	}
	if placement != nil && !matched {
		return nil, errors.New("completed deployment does not match this placement")
	}
	result["deployables"] = outcomes
	return result, nil
}
func hasName(rows []map[string]any, name string) bool {
	if name == "" {
		return false
	}
	for _, r := range rows {
		if col(r, "name") == name {
			return true
		}
	}
	return false
}

func runSite(run map[string]any, name string) (map[string]any, error) {
	var selected map[string]any
	for _, o := range records(run["deployables"]) {
		if col(o, "name") == name && name != "" {
			if selected != nil {
				return nil, errors.New("deployment has ambiguous site outcomes")
			}
			selected = o
		}
	}
	if col(selected, "siteId") == "" || col(selected, "candidateRef") == "" {
		return nil, errors.New("deployment has no staged candidate for this deployable")
	}
	return selected, nil
}
func readSite(ctx context.Context, c Call, run, out map[string]any) (map[string]any, error) {
	id := normalizeID(siteType, col(out, "siteId"))
	if id == "" {
		return nil, errors.New("invalid site outcome")
	}
	row, err := single(ctx, c, "query siteById", map[string]any{"siteId": id})
	if err != nil {
		return nil, err
	}
	if normalizeID(siteType, col(row, "id")) != id || normalizeID(packageType, col(row, "packageId")) != normalizeID(packageType, col(run, "packageId")) || col(row, "packageDeployableName") != col(out, "name") {
		return nil, errors.New("site no longer belongs to this placement")
	}
	return row, nil
}
func siteResult(site map[string]any) map[string]any {
	return map[string]any{"siteId": col(site, "id"), "hostname": col(site, "hostname"), "bundleRef": col(site, "bundleRef"), "candidateRef": col(site, "candidateRef"), "siteStatus": col(site, "status")}
}

func Publish(ctx context.Context, c Call, packageID, runID, name string) (map[string]any, error) {
	run, err := readRun(ctx, c, packageID, runID)
	if err != nil {
		return nil, err
	}
	if col(run, "status") != "succeeded" {
		return nil, errors.New("only a successful deployment can be published")
	}
	out, err := runSite(run, name)
	if err != nil {
		return nil, err
	}
	site, err := readSite(ctx, c, run, out)
	if err != nil {
		return nil, err
	}
	ref := col(out, "candidateRef")
	change := func(action string) error {
		args := map[string]any{"packageId": run["packageId"], "deployable": name, "siteId": site["id"], "candidateRef": ref, "action": action}
		_, err := c(ctx, "builtin packagePublishSiteVersion", args)
		if err != nil {
			return err
		}
		site, err = readSite(ctx, c, run, out)
		return err
	}
	if col(site, "bundleRef") != ref {
		if col(site, "candidateRef") != ref {
			return nil, errors.New("the reviewed candidate is no longer staged")
		}
		if err := change("promote"); err != nil {
			return nil, err
		}
	}
	if col(site, "bundleRef") != ref {
		return nil, errors.New("serving version changed before activation")
	}
	if col(site, "status") != "live" {
		if err := change("activate"); err != nil {
			return nil, err
		}
	}
	if col(site, "bundleRef") != ref || col(site, "status") != "live" {
		return nil, errors.New("the requested version is not live")
	}
	result := siteResult(site)
	result["packageId"] = run["packageId"]
	result["deploymentId"] = run["id"]
	result["status"] = site["status"]
	delete(result, "siteStatus")
	return result, nil
}

func Status(ctx context.Context, c Call, packageID, runID, name string) (map[string]any, error) {
	pid := normalizeID(packageType, packageID)
	if pid == "" || name != "" && runID == "" {
		return nil, errors.New("status needs a package; a deployable also needs its deployment")
	}
	pkg, err := single(ctx, c, "query packageById", map[string]any{"packageId": pid})
	if err != nil {
		return nil, err
	}
	if normalizeID(packageType, col(pkg, "id")) != pid {
		return nil, errors.New("package is unavailable")
	}
	out := map[string]any{"packageId": pkg["id"], "status": col(pkg, "status"), "deployedVersion": col(pkg, "deployedVersion"), "latestKnownVersion": col(pkg, "latestKnownVersion")}
	if runID == "" {
		return out, nil
	}
	run, err := readRun(ctx, c, pid, runID)
	if err != nil {
		return nil, err
	}
	out["deploymentId"], out["runStatus"], out["sourceVersion"] = run["id"], run["status"], col(run, "sourceVersion")
	if name != "" {
		outcome, err := runSite(run, name)
		if err != nil {
			return nil, err
		}
		site, err := readSite(ctx, c, run, outcome)
		if err != nil {
			return nil, err
		}
		for k, v := range siteResult(site) {
			out[k] = v
		}
	}
	return out, nil
}
