package deployables

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

const registrationCredential = "v1:pipelines:sourceCredential"
const publicConnection = "Public repository"

var (
	sourcePackageKey = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
	sourceRepository = regexp.MustCompile("^https://github\\.com/([A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?)/([A-Za-z0-9_.-]{1,100})$")
	sourceRef        = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$")
	choiceName       = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9 .()_-]{0,47}$")
	unsafeChoice     = regexp.MustCompile("(?i)(github[ _-]?(connection|pat)|gh[pousr]_|[a-z0-9_-]{20,}|token|password|secret|bearer|[.]{3})")
)

func validSourceInput(id, remote, ref string) bool {
	parts := sourceRepository.FindStringSubmatch(remote)
	if !sourcePackageKey.MatchString(id) || parts == nil || strings.Contains(parts[1], "--") || parts[2] == "." || parts[2] == ".." || strings.HasSuffix(strings.ToLower(parts[2]), ".git") {
		return false
	}
	if ref == "" {
		return true
	}
	if !sourceRef.MatchString(ref) || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".") {
		return false
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(strings.ToLower(part), ".lock") {
			return false
		}
	}
	return true
}

// canRegister says who may add a repository. Where places decide the permission to connect one is
// enough.
func (r inventoryReader) canRegister() bool {
	return os.Getenv("MEMQL_GENERATED_CHANGES") == "on" && (!discovery.NeedsDataRight() || r.canRead && r.canCreate) &&
		r.pipelineReader && r.can != nil && r.can("app:pipelines/repositories")
}

// Only a display label and a short choice ID cross the Interface boundary.
// The row version stays on the server. A use by another package can update
// the heartbeat, so each confirmation reads the current version again.
type sourceConnection struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	at    time.Time
}

func (r inventoryReader) registrationConnections(ctx context.Context, user string) ([]sourceConnection, error) {
	rows, err := r.read(auth.ContextWithInternalOrigin(ctx), "sourceRegistrationConnections", nil)
	if err != nil {
		return nil, err
	}
	if len(rows) > 50 {
		return nil, inventoryDenied
	}
	choices := make([]sourceConnection, 0, len(rows))
	ids, labels := map[string]bool{}, map[string]bool{strings.ToLower(publicConnection): true}
	for i, row := range rows {
		id, ok := strings.CutPrefix(siteText(row, "id"), registrationCredential+":")
		at := rowTime(row, "createdAt")
		if !ok || !inventoryID.MatchString(id) || ids[id] || at.IsZero() || siteText(row, "ownerUserId") != user || row["host"] != "github.com" || row["status"] != "active" || !rowTime(row, "revokedAt").IsZero() {
			return nil, inventoryDenied
		}
		label := strings.TrimSpace(siteText(row, "label"))
		if !choiceName.MatchString(label) || strings.Contains(label, "  ") || unsafeChoice.MatchString(label) || labels[strings.ToLower(label)] {
			label = fmt.Sprintf("GitHub connection %d", i+1)
		}
		choices = append(choices, sourceConnection{ID: id, Label: label, at: at})
		ids[id], labels[strings.ToLower(label)] = true, true
	}
	return choices, nil
}

func sourceRevision(actor, account, id, remote, ref, connection, label string) string {
	data, _ := json.Marshal([]string{"deployableSource", actor, account, id, remote, ref, connection, label})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

type registerSource func(context.Context, map[string]any) ([]map[string]any, error)

// Build the operands anew on every call. The review performs no repository
// requests. Confirmation uses the existing create-only Pipelines path.
func (r inventoryReader) sourceOnboarding(ctx context.Context, account string, args map[string]any, register registerSource) (map[string]any, error) {
	actor, err := auth.RequirePersonSession(ctx)
	if err != nil || !r.canRegister() {
		return nil, inventoryDenied
	}
	for k, v := range args {
		switch k {
		case "accountId", "packageId", "repoUrl", "repoRef", "connection", "revision":
			if text, ok := v.(string); !ok || k == "connection" && text == "" {
				return nil, memql.ErrInvalidArgument
			}
		default:
			return nil, memql.ErrInvalidArgument
		}
	}
	bare, err := memql.BareAccountID(siteText(args, "accountId"))
	if err != nil || "v1:accounts:account:"+bare != account {
		return nil, inventoryDenied
	}
	if len(args) == 1 {
		options, err := r.registrationConnections(ctx, actor)
		if err != nil {
			return nil, err
		}
		page := map[string]any{"connections": options}
		if r.canPlace() {
			page["canPlace"] = true
		}
		if !discovery.NeedsDataRight() {
			page["canConnect"] = true // those without a website, whoever places them
		}
		// Check the scope again before projecting any package IDs. This
		// read intentionally has no site, deployment or connection join.
		name, of := "recentSourceRegistrations", map[string]any{"accountId": account}
		if !discovery.NeedsDataRight() {
			name, of["ownerUserId"] = "sourceRegistrationsOf", "v1:identity:user:"+memql.BareShortId(actor)
		}
		rows, err := r.ofRepository(auth.ContextWithInternalOrigin(ctx), name, of)
		if err != nil {
			return nil, err
		}
		if len(rows) > 5 {
			return nil, inventoryDenied
		}
		recent := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			id, valid := strings.CutPrefix(siteText(row, "id"), "v1:deployables:package:")
			automatic, ok := row["autoDeploy"].(bool)
			if !valid || !ok || memql.BareShortId(siteText(row, "ownerUserId")) != memql.BareShortId(actor) || row["accountId"] != account || row["status"] != "active" || row["sourceKind"] != "repo" {
				return nil, inventoryDenied
			}
			// Older package IDs can fall outside this form's alphabet.
			if inventoryID.MatchString(id) {
				recent = append(recent, map[string]any{"automatic": automatic, "id": id})
			}
		}
		if len(recent) > 0 {
			page["recent"] = recent
		}
		return page, nil
	}
	id, remote, ref := siteText(args, "packageId"), siteText(args, "repoUrl"), siteText(args, "repoRef")
	choice := siteText(args, "connection")
	if !validSourceInput(id, remote, ref) || choice != "" && !inventoryID.MatchString(choice) {
		return nil, memql.ErrInvalidArgument
	}
	selected := sourceConnection{Label: publicConnection}
	if choice != "" {
		options, err := r.registrationConnections(ctx, actor)
		if err != nil {
			return nil, err
		}
		for _, option := range options {
			if option.ID == choice {
				selected = option
				break
			}
		}
		if selected.ID == "" {
			return nil, inventoryDenied
		}
	}
	revision := sourceRevision(actor, account, id, remote, ref, choice, selected.Label)
	if _, confirm := args["revision"]; !confirm {
		return map[string]any{"packageId": id, "repoUrl": remote, "repoRef": ref, "connectionLabel": selected.Label, "revision": revision}, nil
	}
	if siteText(args, "revision") != revision || register == nil {
		return nil, inventoryDenied
	}
	fields := map[string]any{"packageId": id, "accountId": account, "repoUrl": remote}
	if ref != "" {
		fields["repoRef"] = ref
	}
	if selected.ID != "" {
		full := registrationCredential + ":" + selected.ID
		fields["credentialId"] = full
		ctx = memql.ContextWithRowVersionFence(ctx, registrationCredential, full, selected.at)
	}
	rows, err := register(ctx, fields)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 || siteText(rows[0], "packageId") != "v1:deployables:package:"+id || rows[0]["status"] != "active" {
		return nil, inventoryDenied
	}
	return map[string]any{"packageId": id, "status": "active"}, nil
}

func (p *publisher) registerReviewedSource(ctx context.Context, fields map[string]any) ([]map[string]any, error) {
	q, err := parser.RenderCall("builtin packageRegisterSource", fields)
	if err != nil {
		return nil, err
	}
	result, err := p.engine.Execute(ctx, q)
	if err != nil || result == nil {
		return nil, err
	}
	return memql.MaterializeRows(result.OutputPayload()), nil
}
