// Package campaigns owns an organization's email as rows: the addresses it
// mails, what it sends and as whom, its automations, and what became of each
// message. Only this package writes those rows (guard.go), through its Store
// (store.go).
package campaigns

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/email"

	// A newsletter binding names a site: the tree that declares sites is
	// registered with this one.
	_ "github.com/MemQL/OS/deployables"
)

//go:embed *.memql memql.toml
var tree embed.FS

// appResource is the app's read, which every organization-owned row asks in its
// account, and peopleResource the read of what is about the people who get the
// emails. The three parts are what a change asks there: to write the emails,
// lists and series, to send them, and to set up who they come from and where.
const (
	appName        = "campaigns"
	appResource    = "app:campaigns"
	peopleResource = "app:campaigns/people"

	writePart, sendPart, setUpPart = "app:campaigns/write", "app:campaigns/send", "app:campaigns/set-up"

	linkKeyPart = "app:campaigns/link-key"
)

// rowClass is who makes a concept's rows, which decides what the guard asks of a
// write beyond its permit, internal origin and one account.
type rowClass int

const (
	// ownerMade rows are an organization's emails, lists, series and sending
	// setup: a write asks for the row's part (partOf) in its account, which the
	// instance holds.
	ownerMade rowClass = iota
	// visitorMade rows are written for the people who sign up, follow a link or
	// are mailed, by the app's own work (forOrganization) or by whoever adds a
	// person by hand: a write asks nothing more of its writer than the engine's
	// own data and app checks.
	visitorMade
	// instanceOnly rows are written by the instance alone.
	instanceOnly
)

// rowClasses is every concept of the tree, by its canonical name, with its
// class.
var rowClasses = map[string]rowClass{
	"v1:campaigns:audience":          ownerMade,
	"v1:campaigns:template":          ownerMade,
	"v1:campaigns:senderIdentity":    ownerMade,
	"v1:campaigns:journey":           ownerMade,
	"v1:campaigns:newsletterBinding": ownerMade,
	"v1:campaigns:recipient":         visitorMade,
	"v1:campaigns:consentEvent":      visitorMade,
	"v1:campaigns:newsletterSignup":  visitorMade,
	"v1:campaigns:journeyEnrollment": visitorMade,
	"v1:campaigns:delivery":          visitorMade,
	"v1:campaigns:singleSendReceipt": visitorMade,
	"v1:campaigns:suppression":       instanceOnly,
	engagementConcept:                instanceOnly,
	emailLinksConcept:                ownerMade,
}

// organizationOwned is the concepts whose rows belong to an organization, read
// and written there with the app's read. A send receipt is not among them: it is
// on the record of its owner alone. The suppression list is the instance's.
var organizationOwned = []string{
	"v1:campaigns:audience",
	"v1:campaigns:recipient",
	"v1:campaigns:template",
	"v1:campaigns:senderIdentity",
	"v1:campaigns:consentEvent",
	"v1:campaigns:delivery",
	"v1:campaigns:newsletterBinding",
	"v1:campaigns:newsletterSignup",
	"v1:campaigns:journey",
	"v1:campaigns:journeyEnrollment",
	engagementConcept,
	emailLinksConcept,
}

// shownBy is the permission that shows the rows of each concept where places
// decide. A send receipt names whom the email was for by a digest of their address, so it
// is about them, whoever's record it is on. The sending reads it as the app.
var shownBy = map[string]string{
	"v1:campaigns:audience":          "campaigns/see",
	"v1:campaigns:template":          "campaigns/see",
	"v1:campaigns:senderIdentity":    "campaigns/see",
	"v1:campaigns:newsletterBinding": "campaigns/see",
	"v1:campaigns:journey":           "campaigns/see",
	engagementConcept:                "campaigns/see",
	emailLinksConcept:                "campaigns/see",
	"v1:campaigns:recipient":         "campaigns/people",
	"v1:campaigns:consentEvent":      "campaigns/people",
	"v1:campaigns:delivery":          "campaigns/people",
	"v1:campaigns:newsletterSignup":  "campaigns/people",
	"v1:campaigns:journeyEnrollment": "campaigns/people",
	"v1:campaigns:suppression":       "campaigns/people",
	"v1:campaigns:singleSendReceipt": "campaigns/people",
}

// gateHold is an open write gate: the transaction holding a change's locks. The
// holder gives them up when it is done, and can ask whether they are still held
// (memql.GateHold) before it writes what they exist to protect.
type gateHold interface {
	Release()
	Verify(context.Context) error
}

// Worker is the app's plug-in: the Go that reads and writes campaigns rows
// through its Store, under its locks.
type Worker struct {
	store *Store
	// capable asks whether the caller holds a verb on a resource in an account
	// ((*memql.MemQLEngine).OrganizationCapable).
	capable func(ctx context.Context, account, verb, resource string) bool
	// hold takes the locks of the keys given, in the order given, in one
	// transaction on the gate pool.
	hold   func(ctx context.Context, keys ...string) (gateHold, error)
	logger *slog.Logger
	now    func() time.Time
	// reviewDB is the database that holds the stores' review invitations
	// (deployables.InvitationsSend), nil where there is none.
	reviewDB func() *sql.DB
	// secret reads an instance secret's value as the instance: the wiring's
	// Secrets.Resolve, for the link key's names. Nil until the node is wired.
	secret func(ctx context.Context, name string) (string, error)
	// holder answers which row holds a hostname in the instance's register,
	// and false when none does (memql.Hostnames.Holder).
	holder func(ctx context.Context, host string) (string, bool, error)
	// maxAudience is the most people an audience takes through a site's
	// form (maxAudienceFromEnv).
	maxAudience int
	// mail is the instance's email app, which a step's message is handed to
	// (email.Service, given by the wiring). Nil until the node is wired.
	mail mailer
	// limiter is this node's pace for the email it sends (sendRateFromEnv).
	limiter *rateLimiter
	// newsletterPace is the part of it newsletters may take
	// (newsletterRateFromEnv), so the automations always have the rest.
	newsletterPace *rateLimiter
	// sendTimeout bounds one hand-over of a message (sendTimeoutFromEnv).
	sendTimeout time.Duration
	// maxAttempts is how many attempts a journey's step makes
	// (maxAttemptsFromEnv).
	maxAttempts int
	// passLimit is how long one pass of the drain may run; zero is
	// journeyPassLimit.
	passLimit time.Duration
}

func init() {
	dsl.RegisterTree("campaigns", tree)
	for _, concept := range organizationOwned {
		memql.RegisterOrganizationOwned(concept, appResource)
	}
	for concept, permission := range shownBy {
		memql.RegisterShownBy(concept, permission)
	}
	for concept := range rowClasses {
		memql.RegisterWriteGuard(concept, guardWrite)
	}
	memql.RegisterPlugin("campaigns", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		// The app's changes take write gates on the gate pool and on nothing
		// else: a context without it is refused here, not by the first locked
		// write.
		if p.GateDB == nil {
			return nil, errors.New("campaigns: no GateDB in the plug-in context: the app's changes take write gates on the gate pool (PluginContext.GateDB)")
		}
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("campaigns requires the instance engine")
		}
		gateDB := p.GateDB
		return &Worker{
			store:   NewStore(engine),
			capable: engine.OrganizationCapable,
			hold: func(ctx context.Context, keys ...string) (gateHold, error) {
				db, err := memql.ResolveWriteGatePool(gateDB, "campaigns", "PluginContext.GateDB")
				if err != nil {
					return nil, err
				}
				hold, err := memql.AcquireGateHold(ctx, db, 0, keys...)
				if err != nil {
					return nil, err // a nil gate, never a nil *GateHold in the interface
				}
				return hold, nil
			},
			logger: p.Logger,
			now:    time.Now,
			reviewDB: func() *sql.DB {
				if p.BunDB == nil || p.BunDB() == nil {
					return nil
				}
				return p.BunDB().DB
			},
			holder: engine.Hostnames().Holder,

			maxAudience:    maxAudienceFromEnv(),
			limiter:        newRateLimiter(sendRateFromEnv(), time.Now),
			newsletterPace: newHourlyLimiter(newsletterRateFromEnv(), time.Now),
			sendTimeout:    sendTimeoutFromEnv(),
			maxAttempts:    maxAttemptsFromEnv(),
		}, nil
	})
}

func (*Worker) IntegrationName() string { return "campaigns" }

// Capabilities: the app's builtins (builtins.memql).
func (w *Worker) Capabilities() []memql.IntegrationCapability {
	return append([]memql.IntegrationCapability{
		{Name: "saveTemplate", Description: "Save, publish, archive or restore an organization's email template, or change its purpose", Handler: w.handleSaveTemplate},
		{Name: "saveSender", Description: "Save one of an organization's sending identities", Handler: w.handleSaveSender},
		{Name: "saveAudience", Description: "Save one of an organization's audiences", Handler: w.handleSaveAudience},
		{Name: "saveJourney", Description: "Save one of an organization's email automations", Handler: w.handleSaveJourney},
		{Name: "setJourneyState", Description: "Turn an organization's email automation on, pause it or archive it", Handler: w.handleSetJourneyState},
		{Name: "retryEnrollments", Description: "Start an organization's failed email automation runs again", Handler: w.handleRetryEnrollments},
		{Name: "testEmail", Description: "Send one of an organization's emails once, to one address, as a test", Handler: w.handleTestEmail},
		{Name: "sendNewsletter", Description: "Show what a newsletter would send and to how many, and start it once that is confirmed", Handler: w.handleSendNewsletter},
		{Name: "people", Description: "List or count an audience's people and where each stands", Handler: w.handlePeople},
		{Name: "count", Description: "Count an audience's people, an automation's runs or an email's messages", Handler: w.handleCount},
		{Name: "addPerson", Description: "Add one person to an audience by hand, to be asked to confirm", Handler: w.handleAddPerson},
		{Name: "sendingReadiness", Description: "Say whether an organization can send email now", Handler: w.handleSendingReadiness},
		{Name: "linkKey", Description: "Make the instance's link key, or rotate it", Handler: w.handleLinkKey},
		{Name: "setLinkHost", Description: "Set the host an organization's email links open on", Handler: w.handleSetLinkHost},
		{Name: "configureNewsletter", Description: "Bind a site's newsletter form to an audience of its organization", Handler: w.handleConfigureNewsletter},
		{Name: "subscribe", Description: "Sign a person up to a site's newsletter through the site's form", Handler: w.handleSubscribe},
		{Name: "journeySweep", Description: "Run one pass over every organization's email automations, for the schedule alone", Handler: w.handleJourneySweep},
		{Name: "movePerson", Description: "Move one person of another instance's newsletter into a site's newsletter", Handler: w.handleMovePerson},
	}, scopedCapabilities()...)
}

// nowUTC is the worker's clock, in UTC.
func (w *Worker) nowUTC() time.Time {
	if w.now != nil {
		return w.now().UTC()
	}
	return time.Now().UTC()
}

// argString is a builtin's argument as text, "" when it is absent.
func argString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

// callerUserID is the id of the person or system actor the call is made as, ""
// when the call carries no identity.
func callerUserID(ctx context.Context) string {
	ac, _ := auth.AccessFromContext(ctx)
	if ac == nil {
		return ""
	}
	return ac.UserId
}

// plainJSON is v written as JSON with nothing escaped that JSON does not need
// escaped. encoding/json by default writes each "<", ">" and "&" of a string as
// six bytes (\u003c), a safeguard for JSON that is placed inside HTML; the
// answer of a builtin is not, and an answer that carries an email would be
// several times its size.
func plainJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	// Encode ends what it writes with a newline.
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// resultNode wraps a builtin's answer. It is never stored, and its concept is
// outside the v{major}:{domain}:{name} form so nothing takes it for a row.
func resultNode(kind string, payload map[string]any) ([]memorynodes.MemoryNode, error) {
	body, err := plainJSON(payload)
	if err != nil {
		return nil, fmt.Errorf("campaigns: marshal result: %w", err)
	}
	return []memorynodes.MemoryNode{{
		ID:        kind,
		Concept:   "integration:campaigns:" + kind,
		Type:      memorynodes.NodeTypeObject,
		CreatedAt: time.Now().UTC(),
		Payload:   body,
	}}, nil
}

// defaultMaxAudience is the most people an audience takes through a site's
// form, unless the instance says otherwise. A list this large is more often a
// mistake than an intent.
const defaultMaxAudience = 250000

// maxAudienceFromEnv is MEMQL_CAMPAIGNS_MAX_AUDIENCE when it is a positive
// integer, and defaultMaxAudience otherwise.
func maxAudienceFromEnv() int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("MEMQL_CAMPAIGNS_MAX_AUDIENCE"))); err == nil && n > 0 {
		return n
	}
	return defaultMaxAudience
}

// The send settings' defaults: this node's sends a minute, a journey step's
// attempts, how long one hand-over of a message may take, and the newsletter
// emails an hour. Azure takes 30 emails a minute and 100 an hour from a new
// domain (its default limits, raised on request), so newsletters leave 40 an
// hour to the automations and the sign-in codes.
const (
	defaultSendRate       = 30
	defaultMaxAttempts    = 3
	defaultSendTimeout    = 30 * time.Second
	defaultNewsletterRate = 60
)

// positiveFromEnv is the environment variable name when it is a positive
// integer, and fallback otherwise.
func positiveFromEnv(name string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name))); err == nil && n > 0 {
		return n
	}
	return fallback
}

// sendRateFromEnv is MEMQL_CAMPAIGNS_SEND_RATE_PER_MINUTE, the most email this
// node sends a minute, else defaultSendRate.
func sendRateFromEnv() int {
	return positiveFromEnv("MEMQL_CAMPAIGNS_SEND_RATE_PER_MINUTE", defaultSendRate)
}

// newsletterRateFromEnv is MEMQL_CAMPAIGNS_NEWSLETTER_RATE_PER_HOUR, the most
// newsletter emails this node sends an hour, else defaultNewsletterRate.
func newsletterRateFromEnv() int {
	return positiveFromEnv("MEMQL_CAMPAIGNS_NEWSLETTER_RATE_PER_HOUR", defaultNewsletterRate)
}

// maxAttemptsFromEnv is MEMQL_CAMPAIGNS_MAX_ATTEMPTS, the attempts a journey's
// step makes before its run fails, else defaultMaxAttempts.
func maxAttemptsFromEnv() int {
	return positiveFromEnv("MEMQL_CAMPAIGNS_MAX_ATTEMPTS", defaultMaxAttempts)
}

// sendTimeoutFromEnv is MEMQL_CAMPAIGNS_SEND_TIMEOUT_SECONDS, how long one
// hand-over of a message may take, else defaultSendTimeout.
func sendTimeoutFromEnv() time.Duration {
	if n := positiveFromEnv("MEMQL_CAMPAIGNS_SEND_TIMEOUT_SECONDS", 0); n > 0 {
		return time.Duration(n) * time.Second
	}
	return defaultSendTimeout
}

// mailer is what a step's send asks of the instance's email app
// (email.Service): to reserve a message's receipt, to send the message, and
// to say, sending nothing, what became of a message handed over before and
// when it was accepted.
type mailer interface {
	email.Sender
	email.Reserver
	email.DeliveryOutcomes
	email.AcceptanceTimes
	// Connected says why the email app has no connection to send through.
	Connected(context.Context) error
}
