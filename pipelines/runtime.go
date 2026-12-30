// Pipelines owns repository access. Its credential resolver and automation
// operate on the same package and deployment rows exposed by Deployables.
package pipelines

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/email"
)

const credentialConcept = "v1:pipelines:sourceCredential"
const packageConcept = "v1:deployables:package"
const deploymentConcept = "v1:deployables:packageDeployment"

// snapshotWriter keeps the snapshot of a source, which is never written over.
type snapshotWriter interface {
	PutImmutable(ctx context.Context, key string, data []byte) error
}

type Sources struct {
	engine      memql.QueryRunner
	capable     func(context.Context, string, string, string) bool
	gateDB      func() *sql.DB
	hostedDB    func() *sql.DB
	mailer      email.Sender
	client      *http.Client
	logger      *slog.Logger
	reader      *app.Storage
	writer      snapshotWriter
	callbacksMu sync.RWMutex
	publish     PublishFunc
	taken       func() bool
	building    sync.Mutex // held by the check that builds
	resolved    ResolutionCheck
	reconcile   func(context.Context, string) error
}

func init() {
	memql.RegisterPlugin("pipelines", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("pipelines requires the instance engine")
		}
		return &Sources{engine: p.Engine, capable: engine.OrganizationCapable, gateDB: p.GateDB, hostedDB: func() *sql.DB {
			if p.BunDB == nil || p.BunDB() == nil {
				return nil
			}
			return p.BunDB().DB
		}, client: sourceClient(), logger: p.Logger}, nil
	})
	app.RegisterWiring("pipelines", func(w *app.Wiring) error {
		s, ok := w.Plugin("pipelines").(*Sources)
		if !ok {
			return errors.New("pipelines provider unavailable")
		}
		var err error
		s.mailer, _ = w.Plugin("email").(email.Sender)
		if s.reader, err = w.Storage("packages/snapshots/"); err != nil {
			return err
		}
		s.writer, err = w.ImmutableStorage("packages/snapshots/")
		return err
	})
	memql.RegisterOwnerStampedAtBirth(credentialConcept, "The credential belongs to its issuer.")
	memql.RegisterPersonal(credentialConcept)
	memql.RegisterWriteGuard(credentialConcept, guardCredential)
}
func (*Sources) IntegrationName() string { return "pipelines" }
func (s *Sources) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{{Name: "listPlatformRepositories", Handler: s.listPlatformRepositories}, {Name: "registerSource", Handler: s.registerSource}, {Name: "sourceCredentialCreate", Handler: s.createCredential}, {Name: "sourceCredentialRevoke", Handler: s.revokeCredential}, {Name: "pollUpstream", Handler: s.poll}, {Name: "setAutoDeploy", Handler: s.setAutoDeploy}}
}

// SetPublisher connects Deployables to the automatic poll when both apps are installed.
func (s *Sources) SetPublisher(fn PublishFunc) {
	s.callbacksMu.Lock()
	defer s.callbacksMu.Unlock()
	s.publish = fn
}

// SetTaken says how to tell whether a build is at work in the one place that there is for them.
func (s *Sources) SetTaken(is func() bool) {
	s.callbacksMu.Lock()
	defer s.callbacksMu.Unlock()
	s.taken = is
}

// SetResolutionCheck lets the publisher verify a previously incomplete
// placement. A missing check leaves every refusal pending.
func (s *Sources) SetResolutionCheck(check ResolutionCheck) {
	s.callbacksMu.Lock()
	defer s.callbacksMu.Unlock()
	s.resolved = check
}

// SetReconciler updates the source's deployed version after a successful run has closed.
func (s *Sources) SetReconciler(fn func(context.Context, string) error) {
	s.callbacksMu.Lock()
	defer s.callbacksMu.Unlock()
	s.reconcile = fn
}
func (s *Sources) othersBuild() bool {
	s.callbacksMu.RLock()
	defer s.callbacksMu.RUnlock()
	return s.taken != nil && s.taken()
}

func (s *Sources) publisher() PublishFunc {
	s.callbacksMu.RLock()
	defer s.callbacksMu.RUnlock()
	return s.publish
}
func (s *Sources) afterRun(ctx context.Context, pid string, result map[string]any) {
	if result["status"] != "succeeded" || result["report"] == nil {
		return
	}
	s.callbacksMu.RLock()
	reconcile := s.reconcile
	s.callbacksMu.RUnlock()
	if reconcile != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(auth.ContextWithInternalOrigin(ctx)), 30*time.Second)
		defer cancel()
		if err := reconcile(cleanup, canonical(packageConcept, pid)); err != nil {
			s.logger.Warn("could not reconcile completed deployment", "package", pid, "error", err)
		}
	}
}
func value(row map[string]any, key string) string { v, _ := row[key].(string); return v }
func now() string                                 { return time.Now().UTC().Format(time.RFC3339Nano) }
func rowID(concept string) string                 { return concept + ":" + rand.Text() }
func canonical(concept, id string) string {
	if id == "" {
		return ""
	}
	return concept + ":" + memql.BareShortId(id)
}
func same(a, b string) bool {
	return a != "" && b != "" && memql.BareShortId(a) == memql.BareShortId(b)
}

func nodes(payload map[string]any) ([]memorynodes.MemoryNode, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return []memorynodes.MemoryNode{{ID: rowID("pipelines"), Concept: "integration:pipelines:result", Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: b}}, nil
}
func (s *Sources) query(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
	q, err := parser.RenderCall("query "+name, args)
	if err != nil {
		return nil, err
	}
	var all []map[string]any
	seen := map[string]bool{}
	for {
		r, err := s.engine.Execute(memql.ContextWithFreshRead(ctx), q)
		if err != nil {
			return nil, err
		}
		if r == nil {
			return all, nil
		}
		rows := memql.MaterializeRows(r.OutputPayload())
		all = append(all, rows...)
		meta := r.GetMeta()
		if len(rows) == 0 || meta == nil || meta.Cursor == "" {
			return all, nil
		}
		if seen[meta.Cursor] {
			return nil, errors.New("source query repeated its cursor")
		}
		seen[meta.Cursor] = true
		ctx = memql.ContextWithCursor(ctx, meta.Cursor)
	}
}
func (s *Sources) one(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	rows, err := s.query(ctx, name, args)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("%s: row unavailable", name)
	}
	return rows[0], nil
}
func (s *Sources) write(ctx context.Context, name string, args map[string]any) error {
	if err := WritesUnattended(ctx, name); err != nil {
		return err
	}
	text, err := parser.RenderCall("mutation "+name, args)
	if err != nil {
		return err
	}
	_, err = s.engine.Execute(ctx, text)
	return err
}

// A stored credential lasts longer than a badge at a shared terminal or a program that
// runs for a person, so neither stores one or takes one back.
func (s *Sources) createCredential(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	if err := auth.MayChangeAuthority(ctx); err != nil {
		return nil, err
	}
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac.UserId == "" || ac.Synthetic {
		return nil, errors.New("a personal source credential requires a signed-in user")
	}
	host := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value(args, "host"))), "https://"), "/")
	if host != "github.com" && host != "www.github.com" {
		return nil, errors.New("source_host_unsupported")
	}
	label := strings.TrimSpace(value(args, "label"))
	if label == "" {
		return nil, errors.New("credential label required")
	}
	ciphertext, fingerprint, err := secret.Encrypt(value(args, "token"))
	if err != nil {
		return nil, err
	}
	id := rowID(credentialConcept)
	if err = s.write(auth.ContextWithInternalOrigin(ctx), "createSourceCredential", map[string]any{"credentialId": id, "host": "github.com", "label": label, "encryptedValue": ciphertext, "fingerprint": fingerprint}); err != nil {
		return nil, err
	}
	return nodes(map[string]any{"credentialId": id, "fingerprint": fingerprint})
}
func (s *Sources) revokeCredential(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	if err := auth.MayChangeAuthority(ctx); err != nil {
		return nil, err
	}
	id := value(args, "credentialId")
	if err := s.write(ctx, "revokeSourceCredential", map[string]any{"credentialId": id}); err != nil {
		return nil, err
	}
	return nodes(map[string]any{"credentialId": id, "status": "revoked"})
}
func (s *Sources) setAutoDeploy(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	set := func() error {
		return s.write(ctx, "setPackageAutoDeploy", map[string]any{"packageId": args["packageId"], "autoDeploy": args["autoDeploy"]})
	}
	if byPlace() {
		// The version that a website serves is written there too, right after it changed. What this goes
		// by is read and judged anew then.
		set = func() (err error) {
			for range 3 {
				if err = s.setAutoDeployByPlace(ctx, args); !errors.Is(err, memql.ErrRowVersionChanged) {
					break
				}
			}
			return err
		}
	}
	if err := set(); err != nil {
		return nil, err
	}
	return nodes(args)
}
func (s *Sources) token(ctx context.Context, row map[string]any) (string, error) {
	return s.resolveToken(ctx, row, true)
}
func (s *Sources) resolveToken(ctx context.Context, row map[string]any, noteUse bool) (string, error) {
	id := value(row, "credentialId")
	if id == "" {
		return "", nil
	}
	token, lastUsed, err := readSourceCredential(ctx, s.engine, id, ReadBy(row))
	if err != nil {
		return "", err
	}
	if last, _ := time.Parse(time.RFC3339Nano, lastUsed); noteUse && time.Since(last) > time.Hour {
		server, err := asPipeline(ctx)
		if err != nil {
			return "", err
		}
		if err := s.write(server, "touchSourceCredential", map[string]any{"credentialId": id, "lastUsedAt": now()}); err != nil {
			return "", err
		}
	}
	return token, nil
}

// readSourceCredential opens a credential of a person, and of nobody else: one that is not theirs is
// not found. The instance reads it, always anew. The fetcher may record a heartbeat separately.
// Write guards only read.
func readSourceCredential(ctx context.Context, runner memql.QueryRunner, rawID, person string) (token, lastUsed string, err error) {
	gone := func(code string) error { return endedConnection{why: EndedRevoked, error: errors.New(code)} }
	id := sourceID(credentialConcept, rawID)
	if id == "" || person == "" {
		return "", "", gone("credential_not_found")
	}
	q, err := parser.RenderCall("query sourceCredentialSealedById", map[string]any{"credentialId": id, "ownerUserId": canonical(userConcept, person)})
	if err != nil {
		return "", "", err
	}
	server, err := asPipeline(ctx)
	if err != nil {
		return "", "", err
	}
	reading, failures := auth.ContextWithReadFailures(memql.ContextWithFreshRead(server))
	result, err := runner.Execute(reading, q)
	if err = cmp.Or(err, failures.Err()); err != nil {
		auth.NoteReadFailure(ctx, err)
		return "", "", fmt.Errorf("the connection cannot be read now: %w", err)
	}
	if result == nil {
		return "", "", gone("credential_not_found")
	}
	rows := memql.MaterializeRows(result.OutputPayload())
	if len(rows) != 1 {
		return "", "", gone("credential_not_found")
	}
	cred := rows[0]
	if !same(value(cred, "id"), id) || !same(value(cred, "ownerUserId"), person) || value(cred, "host") != "github.com" {
		return "", "", gone("credential_not_found")
	}
	if value(cred, "status") != "active" {
		return "", "", gone("credential_revoked")
	}
	token, err = secret.Decrypt(value(cred, "encryptedValue"))
	if err != nil || token == "" {
		return "", "", errors.New("credential could not be unsealed")
	}
	return token, value(cred, "lastUsedAt"), nil
}

// Snapshot holds a verified commit and its offline build plan. Call Close
// after analysis or publication to remove the temporary expanded source.
type Snapshot struct {
	Version, ArtifactID string
	Tree                fs.FS
	Report              *packages.Report
	source              *sourceTree
}

func (s *Snapshot) Close() error { return s.source.Close() }
func (s *Sources) packageRow(ctx context.Context, id string) (map[string]any, error) {
	row, err := s.one(ctx, "packageById", map[string]any{"packageId": id})
	if err != nil {
		return nil, err
	}
	if value(row, "status") != "active" || value(row, "sourceKind") != "repo" {
		return nil, errors.New("source is not active")
	}
	return row, nil
}
func (s *Sources) Fetch(ctx context.Context, packageID string) (*Snapshot, error) {
	row, err := s.packageRow(ctx, packageID)
	if err != nil {
		return nil, err
	}
	if err = s.deployAccess(ctx, row); err != nil {
		return nil, err
	}
	d, err := s.inspectUpstream(ctx, row, true)
	if err != nil {
		return nil, err
	}
	return s.storeDownload(ctx, row, d)
}
func analyzeSnapshot(raw []byte, key, version string, platform bool) (*Snapshot, error) {
	tree, err := snapshotTree(raw, packages.Limits{})
	if err != nil {
		return nil, err
	}
	var report *packages.Report
	if platform {
		report, err = packages.Analyze(tree, packages.Options{SourceVersion: version})
	} else {
		report, err = analyzeProject(tree, version)
	}
	if err != nil {
		_ = tree.Close()
		return nil, err
	}
	return &Snapshot{Version: version, ArtifactID: "blob://" + key, Tree: tree, Report: report, source: tree}, nil
}
func (s *Sources) ReadSnapshot(ctx context.Context, packageID, artifactID string) (*Snapshot, error) {
	row, err := s.packageRow(ctx, packageID)
	if err != nil {
		return nil, err
	}
	if err = s.deployAccess(ctx, row); err != nil {
		return nil, err
	}
	file := strings.TrimPrefix(artifactID, "blob://")
	idx := strings.LastIndex(file, "/")
	if idx < 0 {
		return nil, errors.New("invalid snapshot reference")
	}
	version := strings.TrimSuffix(file[idx+1:], ".tar.gz")
	key, err := snapshotKey(canonical(packageConcept, value(row, "id")), version)
	if err != nil || artifactID != "blob://"+key {
		return nil, errors.New("snapshot does not belong to this package")
	}
	data, err := s.reader.ReadWithLimit(ctx, key, packages.DefaultMaxSourceBytes)
	if err != nil {
		return nil, err
	}
	repo, err := githubRepository(value(row, "repoUrl"))
	if err != nil {
		return nil, err
	}
	return analyzeSnapshot(data, key, version, isPlatformRepository(repo))
}
