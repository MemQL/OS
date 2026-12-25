// os-deploy runs headless Deployables operations through the public SDK.
package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/core/publicerror"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/internal/apistream"
	"github.com/MemQL/OS/internal/deploycmd"
	"github.com/MemQL/OS/wholesale/fields"
)

const usage = `os-deploy COMMAND [OPTIONS]

  list
  sandbox    --site ID
  sandbox-store --site ID --domain SHOP.myshopify.com [--api-version VERSION]
  track      --package ID --auto on|off
  credential --label LABEL
  credential-revoke --id ID
  register   --package ID --account ID --repo URL [--ref REF] [--credential ID]
  analyze    --package ID
  confirm    --package ID --run ID [--deployable NAME --hostname HOST]
  publish    --package ID --run ID --deployable NAME
  status     --package ID [--run ID [--deployable NAME]]
  store      --site ID --domain SHOP.myshopify.com [--api-version VERSION]
  settings   --site ID --file SETTINGS.json
  sandbox-settings --site ID --file SETTINGS.json
  shopper-forms --site ID --state on|off
  domain-add --site ID --hostname HOST
  domains    --site ID
  domain     --id ID
  domain-remove --id ID
  organization-name --account ID --name NAME
  email-connection --endpoint https://RESOURCE.communication.azure.com
  email-feedback --account ID --subscription NAME --topic RESOURCE_ID
  email-feedback-clear
  wholesale-settings --site ID --store ID --applications open|closed [--fields FILE] [--team-email ADDRESS --team-sender ID | --team-email none]
  wholesale-applications --site ID --store ID [--limit N]
  wholesale-application --id ID [--reveal FIELD]
  wholesale-decide --id ID --decision approve|reject|revoke
  wholesale-record --id ID --what access-verified|access-failed|access-retry|terms-checked|terms-signed|contacted|contact-failed [--reference REFERENCE]
  wholesale-document --site ID --kind terms|map|price-sheet --version LABEL --file FILE
  wholesale-program --site ID [--terms optional|checked|signed] [--follow-up on|off]
  wholesale-work --site ID
  wholesale-export --site ID --file FILE
  wholesale-emails --site ID [--sender ID|none] [--terms-template ID|none] [--approved-template ID|none] [--rejected-template ID|none] [--revoked-template ID|none] [--statement TEXT|none]
  wholesale-send --id ID
  email-apply --account ID --dir DIR
  email-journey --id ID --state on|paused|archived [--short-waits]
  email-retry --journey ID [--enrollment ID]
  email-status --account ID
  email-link-key [--rotate]
  email-links --account ID --site ID --hostname HOST
  newsletter --site ID --audience ID --consent-file FILE --state on|off [--testing-audience ID]
  email-move --account ID --site ID --file PEOPLE.jsonl [--dry-run]

Set MEMQL_ENDPOINT to the API's web address, wss://HOST, or to its gRPC endpoint,
and MEMQL_ACCESS_TOKEN to a signed-in operator's token. Use TLS outside loopback.
MEMQL_CA_FILE can name a private CA for either.
Credential-revoke takes the ID that credential printed. A revoked credential
is refused by every later fetch and poll, and it cannot be turned back on.
Use MEMQL_REPO_TOKEN for credential, MEMQL_STOREFRONT_TOKEN for store and
sandbox-store, MEMQL_ACS_ACCESS_KEY for email-connection, and
MEMQL_ACS_FEEDBACK_SECRET for email-feedback.
Both store operations and the email-connection and email-feedback commands
require a signed-in instance owner.
Sandbox-store only uses the staged testing binding. Sandbox returns the gated address.
Email-connection sends no mail: it checks the key with one request to the
resource, then seals the endpoint and the key in the instance.
Email-feedback sets the receiver of the delivery reports Azure Event Grid
posts for the resource to POST https://os.DOMAIN/email/events/azure: the
organization whose send receipts the reports are matched in, the event
subscription's name and the resource's id as its topic, sealed in the instance
with the secret the subscription sends as Authorization: Bearer. It asks
nothing of Azure and prints only the secret's fingerprint. The subscription
must send the event type Microsoft.Communication.EmailDeliveryReportReceived
in the Event Grid schema, with the static delivery attributes Authorization:
Bearer SECRET, marked secret, and X-Memql-Email-Account: ID. Running it again
replaces the receiver; email-feedback-clear clears it, and every report is
refused from then on.

Each command prints one JSON result. Review the exact revision and deployables
from analyze before confirming its deploymentId. Confirm stages the candidate.
Publish selects that run's version and makes the named deployable live.
Settings and sandbox-settings replace a site's production or sandbox settings
with the JSON object of string values in the file.
Shopper-forms switches on or off the forms and reads a site answers under
/_memql/forms/ and /_memql/reads/ on its hosts.
Domain-add binds a hostname of the client's own to a site's production version
and prints the DNS records to publish; domain prints them again with where the
binding is. The instance checks them every two minutes, then issues a
certificate and serves the site at the hostname. Domain-remove takes it down.
Organization-name changes the name an organization goes by: the one the pages
its emails link to show, and {{accountName}} says. The instance's own
organization is the account self. The instance owner may run it.
Wholesale-settings opens or closes a store's wholesale applications through the
site its program belongs to, which must serve the store; an owner or developer
runs it. It prints the store's settings as the instance holds them.
With --fields it also declares the fields the store's application takes beyond
its own, from a file of one JSON array of them, replacing the declared ones;
without it they are kept. Declaring fields needs the reveal part too, since a
field may be sealed.
With --team-email and --team-sender it also names where the store's team is
told of its applications, one email for each, and the sender those go out as:
an active one of the store's organization, by the id email-apply printed, with
another address than the team's. Applications nobody has decided on yet are
told of too. --team-email none clears both, and nobody is told; without either
option they are kept.
Wholesale-applications lists a store's applications through a site that serves
it, newest first: at most --limit of them, 50 when not given, each with its
details, the fingerprints of its sealed fields, never a sealed value, and its
notice: whether the store's team was told of it, since when, or why not.
Wholesale-application shows one application, the decision on it, whether the
buyer has access in the store, the emails to the applicant and what became of
each, the steps open to you now and the record of what was decided, checked and
accepted. --reveal FIELD also prints that one sealed field's
value, and the instance records who asked. Whoever holds app:wholesale/reveal
where the application lives may reveal.
Wholesale-decide records a merchant's decision: approve or reject an application
that waits, or revoke an approval. It is for a person of the store's
organization who holds the decision grant, never an operator of the instance. It
prints the application as it stands then.
Wholesale-record records what a person checked or did outside the instance.
Terms-checked, terms-signed, contacted and contact-failed each take a
--reference to the evidence, a short code and never a name or an address. The
others are about the buyer's access in the store: that it is there after an
approval, and gone after a revocation.
Wholesale-document saves a new version of the store's terms, its minimum
advertised price (MAP) policy or its price sheet from a text file, at most 32768
bytes long, with a label no current version has. It prints the digest of what the
instance holds then. Earlier versions are kept.
Wholesale-program shows the store's program: its documents, its rules and the
steps open to you. --terms says what an approval needs first: nothing, a check
of the terms that a person records, or a signed copy. --follow-up turns the
record of contacts on or off.
Wholesale-work lists what waits for a person, one next step for each
application, the most pressing first.
Wholesale-export writes the store's record to a new file that only you can read:
the program with its current documents, and every application with its decision,
its record, its notice and its emails, never a sealed value. It prints how many it wrote. It
never replaces a file, and writes none when an application cannot be read.
Wholesale-emails shows what a store's applicants and buyers are written with:
the sender, a template for each email and the statement an applicant accepts.
The options change what they name and keep the rest; none clears it, and
--sender none writes to nobody. Each template is a ready one of the store's
organization with the purpose transactional, by the id email-apply printed. The
terms email goes to an applicant while --terms is checked, and brings the link to
read and accept them. The approved email brings the link to the price sheet once
access was verified, the revoked one follows a verified removal, and the rejected
one a rejection. An email goes by itself for what happens after it was chosen.
Wholesale-send sends one applicant the email the application stands for now, or
sends it again: the links in the ones before it stop working once it has gone.
Email-apply makes an organization's senders, audiences, templates and journeys
what the files in DIR say: senders.json, audiences.json, templates/SLUG.json
with SLUG.txt and an optional SLUG.html, and journeys/SLUG.json, each optional.
Each item's id comes from the account, its kind and its slug, so a second run
of the same files changes nothing. Email-apply never turns a journey on, and
stops before it writes anything when a file changes a journey that is on.
Email-journey turns a journey on, pauses or archives it, by the id email-apply
printed; a wait under one hour needs --short-waits. Email-retry starts the
journey's failed runs again, or the one named. A run whose email may have gone
is not started again: it stays failed, and email-retry counts it as unconfirmed
beside the runs it retried. Email-status reads whether the
organization can send, its audiences and its journeys, and changes nothing.
Email-link-key makes the instance's link key inside the instance and prints
only its fingerprint. --rotate keeps the current key as the previous one, so
links already sent keep working, and drops the key before it. Only a signed-in
instance owner may run it.
Email-links sets the host an organization's email links open on: the site's
production hostname or one of its live custom domains, never a test-- host.
Newsletter binds a site's sign-up form to an audience of the site's
organization, by the id email-apply printed, and turns its sign-ups on or off;
it needs the instance owner. FILE holds the consent sentence the form shows,
word for word. It prints the revision the form sends as consentRevision: the
same binding again prints the same one, and any change prints a new one. It
leaves the site's switch to shopper-forms. --testing-audience names another
audience, by its id, that sign-ups on the site's testing address join instead;
without it the binding has none, and those sign-ups write nothing. It prints
the testing list too, empty when there is none.
Email-move moves the people of another instance's newsletter into a site's
newsletter, one per line of the file, as that instance held them. The file
must be readable by its owner alone. It prints counts only, and --dry-run
writes nothing. Moving the same file again writes only what is missing.
`

type specification struct{ required, optional string }

var commands = map[string]specification{
	"credential": {"label", ""}, "credential-revoke": {"id", ""}, "register": {"package account repo", "ref credential"},
	"analyze": {"package", ""}, "confirm": {"package run", "deployable hostname"},
	"publish": {"package run deployable", ""}, "status": {"package", "run deployable"},
	"store": {"site domain", "api-version"}, "sandbox-store": {"site domain", "api-version"},
	"sandbox": {"site", ""}, "track": {"package auto", ""}, "list": {"", ""},
	"settings": {"site file", ""}, "shopper-forms": {"site state", ""}, "sandbox-settings": {"site file", ""},
	"domain-add": {"site hostname", ""}, "domains": {"site", ""}, "domain": {"id", ""}, "domain-remove": {"id", ""},
	"organization-name": {"account name", ""},
	"email-connection":  {"endpoint", ""}, "wholesale-settings": {"site store applications", "fields team-email team-sender"},
	"email-feedback": {"account subscription topic", ""}, "email-feedback-clear": {"", ""},
	"wholesale-applications": {"site store", "limit"}, "wholesale-application": {"id", "reveal"},
	"wholesale-decide": {"id decision", ""}, "wholesale-record": {"id what", "reference"},
	"wholesale-document": {"site kind version file", ""}, "wholesale-program": {"site", "terms follow-up"},
	"wholesale-work": {"site", ""}, "wholesale-export": {"site file", ""},
	"wholesale-emails": {"site", "sender terms-template approved-template rejected-template revoked-template statement"}, "wholesale-send": {"id", ""},
	"email-apply": {"account dir", ""}, "email-journey": {"id state", ""}, "email-retry": {"journey", "enrollment"}, "email-status": {"account", ""},
	"email-link-key": {"", ""},
	"email-links":    {"account site hostname", ""},
	"newsletter":     {"site audience consent-file state", "testing-audience"},
	"email-move":     {"account site file", ""},
}

// switches names, for each command that takes one, its switch: an option
// named alone, with no value, at most once.
var switches = map[string]string{"email-journey": "short-waits", "email-link-key": "rotate", "email-move": "dry-run"}

// secretVariables names, for each command that carries a secret, the
// environment variable it reads the secret from: a secret is never an
// argument.
var secretVariables = map[string]string{
	"credential":       "MEMQL_REPO_TOKEN",
	"store":            "MEMQL_STOREFRONT_TOKEN",
	"sandbox-store":    "MEMQL_STOREFRONT_TOKEN",
	"email-connection": "MEMQL_ACS_ACCESS_KEY",
	"email-feedback":   "MEMQL_ACS_FEEDBACK_SECRET",
}

type command struct {
	name   string
	values map[string]string
}

func parseCommand(args []string) (command, error) {
	invalid := errors.New("invalid command or options; use os-deploy --help")
	if len(args) == 0 {
		return command{}, invalid
	}
	spec, ok := commands[args[0]]
	if !ok {
		return command{}, invalid
	}
	c := command{name: args[0], values: map[string]string{}}
	allowed := strings.Fields(spec.required + " " + spec.optional)
	for i := 1; i < len(args); i++ {
		key, flag := strings.CutPrefix(args[i], "--")
		key, value, inline := strings.Cut(key, "=")
		if name, ok := switches[c.name]; ok && flag && key == name {
			if inline || c.values[key] != "" {
				return command{}, invalid
			}
			c.values[key] = "on"
			continue
		}
		if !flag || !contains(allowed, key) || c.values[key] != "" {
			return command{}, invalid
		}
		if !inline {
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return command{}, invalid
			}
			value = args[i]
		}
		if strings.TrimSpace(value) == "" {
			return command{}, invalid
		}
		c.values[key] = value
	}
	for _, k := range strings.Fields(spec.required) {
		if c.values[k] == "" {
			return command{}, invalid
		}
	}
	if c.name == "track" && c.values["auto"] != "on" && c.values["auto"] != "off" {
		return command{}, invalid
	}
	if c.name == "shopper-forms" && c.values["state"] != "on" && c.values["state"] != "off" {
		return command{}, invalid
	}
	if c.name == "wholesale-settings" && c.values["applications"] != "open" && c.values["applications"] != "closed" {
		return command{}, invalid
	}
	// An address goes with its sender, and "none" goes alone.
	if team := c.values["team-email"]; c.name == "wholesale-settings" && (team == "" || team == "none") != (c.values["team-sender"] == "") {
		return command{}, invalid
	}
	if c.name == "wholesale-applications" && c.values["limit"] != "" {
		if n, err := strconv.Atoi(c.values["limit"]); err != nil || n < 1 || n > deploycmd.MaxApplications {
			return command{}, invalid
		}
	}
	if c.name == "wholesale-decide" && !contains(deploycmd.ApplicationDecisions, c.values["decision"]) {
		return command{}, invalid
	}
	if c.name == "wholesale-record" {
		if step, ok := deploycmd.RecordedSteps[c.values["what"]]; !ok || step.Reference != (c.values["reference"] != "") {
			return command{}, invalid
		}
	}
	if c.name == "wholesale-document" && deploycmd.ProgramDocuments[c.values["kind"]] == "" {
		return command{}, invalid
	}
	if terms, follow := c.values["terms"], c.values["follow-up"]; c.name == "wholesale-program" &&
		(terms != "" && deploycmd.TermsRules[terms] == "" || follow != "" && deploycmd.FollowUps[follow] == "") {
		return command{}, invalid
	}
	if c.name == "confirm" && (c.values["deployable"] == "") != (c.values["hostname"] == "") || c.name == "status" && c.values["deployable"] != "" && c.values["run"] == "" {
		return command{}, invalid
	}
	if c.name == "email-journey" && c.values["state"] != "on" && c.values["state"] != "paused" && c.values["state"] != "archived" {
		return command{}, invalid
	}
	if c.name == "newsletter" && c.values["state"] != "on" && c.values["state"] != "off" {
		return command{}, invalid
	}
	return c, nil
}

func contains(keys []string, key string) bool {
	for _, k := range keys {
		if k == key {
			return true
		}
	}
	return false
}

// webAddress reports whether an endpoint is the API's web address, which takes
// a web socket, in place of its gRPC endpoint.
func webAddress(endpoint string) bool {
	return strings.HasPrefix(endpoint, "wss://") || strings.HasPrefix(endpoint, "ws://")
}

func checkEndpoint(endpoint string) error {
	invalid := errors.New("MEMQL_ENDPOINT must be the API's web address, wss://HOST, or name its gRPC host and port; use TLS outside loopback")
	if endpoint == "" || strings.ContainsAny(endpoint, " \t\r\n@?#") {
		return invalid
	}
	if webAddress(endpoint) {
		// The rules are those of a gRPC endpoint with a scheme.
		endpoint = "http" + strings.TrimPrefix(endpoint, "ws")
	}
	if strings.Contains(endpoint, "://") {
		u, err := url.Parse(endpoint)
		if err != nil || u.User != nil || u.Host == "" || (u.Path != "" && u.Path != "/") {
			return invalid
		}
	} else if strings.Contains(endpoint, "/") {
		return invalid
	}
	dial, tls, err := client.ParseClusterEndpoint(endpoint)
	if err != nil {
		return invalid
	}
	host, _, err := net.SplitHostPort(dial)
	if err != nil || host == "" {
		return invalid
	}
	if !tls && host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return invalid
	}
	return nil
}

func publicCallError(err error) error {
	var reference string
	var q *client.QueryError
	var closed *apistream.Closed
	switch {
	case errors.As(err, &q):
		reference = q.Reference
	case errors.As(err, &closed):
		reference = closed.Reason
	}
	if publicerror.IsRef(reference) {
		return fmt.Errorf("the instance refused or could not complete the operation; reference %s", reference)
	}
	return errors.New("the instance could not complete the operation")
}

// connect opens the API's message stream, over a web socket at the API's web
// address and over gRPC at any other endpoint. The function it returns ends it.
func connect(ctx context.Context, cfg client.ConnectConfig) (*client.Dispatcher, func(), error) {
	if webAddress(cfg.Endpoint) {
		stream, err := apistream.Dial(ctx, cfg.Endpoint, apistream.Options{Token: cfg.Token, RootCAs: cfg.RootCAs})
		if err != nil {
			return nil, nil, err
		}
		d := client.NewDispatcher(stream, nil)
		go d.Run()
		return d, func() { stream.CloseSend() }, nil
	}
	dial, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := client.Connect(dial, cfg)
	if err != nil {
		return nil, nil, errors.New("could not connect to the API; check endpoint, certificate and access token")
	}
	return conn.Dispatcher(), conn.Close, nil
}

func (c command) perform(ctx context.Context, call deploycmd.Call, secret string) (map[string]any, error) {
	v := c.values
	switch c.name {
	case "list":
		return deploycmd.List(ctx, call)
	case "sandbox":
		return deploycmd.Sandbox(ctx, call, v["site"])
	case "track":
		return deploycmd.Track(ctx, call, v["package"], v["auto"] == "on")
	case "sandbox-store":
		return deploycmd.SandboxStore(ctx, call, v["site"], v["domain"], v["api-version"], secret)
	case "credential":
		return deploycmd.Credential(ctx, call, v["label"], secret)
	case "credential-revoke":
		return deploycmd.CredentialRevoke(ctx, call, v["id"])
	case "register":
		return deploycmd.Register(ctx, call, v["package"], v["account"], v["repo"], v["ref"], v["credential"])
	case "analyze":
		return deploycmd.Analyze(ctx, call, v["package"])
	case "confirm":
		var place *deploycmd.Placement
		if v["hostname"] != "" {
			place = &deploycmd.Placement{Deployable: v["deployable"], Hostname: v["hostname"]}
		}
		return deploycmd.Confirm(ctx, call, v["package"], v["run"], place)
	case "publish":
		return deploycmd.Publish(ctx, call, v["package"], v["run"], v["deployable"])
	case "store":
		return deploycmd.Store(ctx, call, v["site"], v["domain"], v["api-version"], secret)
	case "settings", "sandbox-settings":
		settings, err := readSettings(v["file"])
		if err != nil {
			return nil, err
		}
		return deploycmd.Settings(ctx, call, v["site"], settings, c.name == "sandbox-settings")
	case "shopper-forms":
		return deploycmd.ShopperForms(ctx, call, v["site"], v["state"] == "on")
	case "domain-add":
		return deploycmd.DomainAdd(ctx, call, v["site"], v["hostname"])
	case "domains":
		return deploycmd.Domains(ctx, call, v["site"])
	case "domain":
		return deploycmd.Domain(ctx, call, v["id"])
	case "domain-remove":
		return deploycmd.DomainRemove(ctx, call, v["id"])
	case "email-connection":
		return deploycmd.EmailConnection(ctx, call, v["endpoint"], secret)
	case "email-feedback":
		return deploycmd.EmailFeedback(ctx, call, v["account"], v["subscription"], v["topic"], secret)
	case "email-feedback-clear":
		return deploycmd.EmailFeedbackClear(ctx, call)
	case "wholesale-settings":
		in := deploycmd.WholesaleSettingsInput{SiteID: v["site"], StoreID: v["store"], Open: v["applications"] == "open"}
		if v["fields"] != "" {
			declared, err := readFields(v["fields"])
			if err != nil {
				return nil, err
			}
			in.Fields = declared
		}
		switch team := v["team-email"]; team {
		case "":
		case "none":
			in.Team = &deploycmd.WholesaleTeam{}
		default:
			in.Team = &deploycmd.WholesaleTeam{Email: team, SenderID: v["team-sender"]}
		}
		return deploycmd.WholesaleSettings(ctx, call, in)
	case "wholesale-applications":
		limit := deploycmd.MaxApplications
		if v["limit"] != "" {
			limit, _ = strconv.Atoi(v["limit"])
		}
		return deploycmd.WholesaleApplications(ctx, call, v["site"], v["store"], limit)
	case "wholesale-application":
		return deploycmd.WholesaleApplication(ctx, call, v["id"], v["reveal"])
	case "wholesale-decide":
		return deploycmd.WholesaleDecide(ctx, call, v["id"], v["decision"])
	case "wholesale-record":
		return deploycmd.WholesaleRecord(ctx, call, v["id"], v["what"], v["reference"])
	case "wholesale-document":
		text, err := os.ReadFile(v["file"])
		if err != nil {
			return nil, errors.New("cannot read the document's file")
		}
		return deploycmd.WholesaleDocument(ctx, call, v["site"], v["kind"], v["version"], string(text))
	case "wholesale-program":
		return deploycmd.WholesaleProgram(ctx, call, v["site"], v["terms"], v["follow-up"])
	case "wholesale-work":
		return deploycmd.WholesaleWork(ctx, call, v["site"])
	case "wholesale-emails":
		in := deploycmd.WholesaleEmailsInput{SiteID: v["site"], SenderID: v["sender"], Statement: v["statement"], Templates: map[string]string{}}
		for _, email := range deploycmd.ApplicantEmails {
			if template := v[email+"-template"]; template != "" {
				in.Templates[email] = template
			}
		}
		return deploycmd.WholesaleEmails(ctx, call, in)
	case "wholesale-send":
		return deploycmd.WholesaleSend(ctx, call, v["id"])
	case "wholesale-export":
		record, err := deploycmd.WholesaleExport(ctx, call, v["site"])
		if err != nil {
			return nil, err
		}
		if err := writeNew(v["file"], record); err != nil {
			return nil, err
		}
		applications, _ := record["applications"].([]map[string]any)
		answer := map[string]any{"siteId": record["siteId"], "file": v["file"], "applications": len(applications)}
		if left, ok := record["notShown"]; ok {
			answer["notShown"] = left
		}
		return answer, nil
	case "email-apply":
		// An error read through os.DirFS names no folder: name a missing or
		// unreadable --dir here.
		if _, err := os.ReadDir(v["dir"]); err != nil {
			return nil, fmt.Errorf("--dir: %w", err)
		}
		return deploycmd.EmailApply(ctx, call, v["account"], os.DirFS(v["dir"]))
	case "email-journey":
		return deploycmd.EmailJourney(ctx, call, v["id"], v["state"], v["short-waits"] != "")
	case "email-retry":
		return deploycmd.EmailRetry(ctx, call, v["journey"], v["enrollment"])
	case "email-status":
		return deploycmd.EmailStatus(ctx, call, v["account"])
	case "organization-name":
		return deploycmd.OrganizationName(ctx, call, v["account"], v["name"])
	case "email-link-key":
		return deploycmd.EmailLinkKey(ctx, call, v["rotate"] != "")
	case "email-links":
		return deploycmd.EmailLinks(ctx, call, v["account"], v["site"], v["hostname"])
	case "newsletter":
		consent, err := os.ReadFile(v["consent-file"])
		if err != nil {
			return nil, errors.New("cannot read the consent file")
		}
		return deploycmd.Newsletter(ctx, call, v["site"], v["audience"], v["testing-audience"], string(consent), v["state"] == "on")
	case "email-move":
		people, err := readPeople(v["file"])
		if err != nil {
			return nil, err
		}
		return deploycmd.EmailMove(ctx, call, v["account"], v["site"], people, v["dry-run"] != "")
	default:
		return deploycmd.Status(ctx, call, v["package"], v["run"], v["deployable"])
	}
}

// readSettings reads a settings file: one JSON object whose values are strings.
func readSettings(path string) (map[string]string, error) {
	invalid := errors.New("the settings file must hold one JSON object of string values")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read the settings file")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var settings map[string]string
	if err := dec.Decode(&settings); err != nil || settings == nil {
		return nil, invalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, invalid
	}
	return settings, nil
}

// readFields reads a fields file: one JSON array of field declarations, held
// to the rules and read into the form a store's settings hold them in.
func readFields(path string) ([]map[string]any, error) {
	invalid := errors.New("the fields file must hold one JSON array of field declarations")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read the fields file")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw []any
	if err := dec.Decode(&raw); err != nil || raw == nil {
		return nil, invalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, invalid
	}
	decl, err := fields.Parse(raw)
	if err == nil {
		err = fields.Check(decl)
	}
	if err != nil {
		return nil, fmt.Errorf("the fields file is refused: %w", err)
	}
	return fields.Values(decl), nil
}

// writeNew writes a record that names people as JSON to a file that is not there
// yet and that its owner alone can read. A write that fails leaves none.
func writeNew(path string, record map[string]any) error {
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("cannot make the export's file; it must not exist yet, in a folder you can write to")
	}
	_, err = file.Write(append(data, '\n'))
	if err = errors.Join(err, file.Close()); err != nil {
		os.Remove(path)
		return errors.New("the export's file could not be written")
	}
	return nil
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		_, err := io.WriteString(stdout, usage)
		return err
	}
	c, err := parseCommand(args)
	if err != nil {
		return err
	}
	cfg := client.ConnectConfig{Endpoint: os.Getenv("MEMQL_ENDPOINT"), Token: os.Getenv("MEMQL_ACCESS_TOKEN")}
	if err := checkEndpoint(cfg.Endpoint); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return errors.New("set MEMQL_ACCESS_TOKEN to a signed-in operator token")
	}
	if f := os.Getenv("MEMQL_CA_FILE"); f != "" {
		pem, err := os.ReadFile(f)
		if err != nil {
			return errors.New("cannot read MEMQL_CA_FILE")
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return errors.New("MEMQL_CA_FILE contains no CA certificates")
		}
		cfg.RootCAs = pool
	}
	var secret string
	if variable, ok := secretVariables[c.name]; ok {
		secret = os.Getenv(variable)
		if strings.TrimSpace(secret) == "" {
			return fmt.Errorf("set %s for this operation", variable)
		}
	}
	dispatcher, end, err := connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer end()
	queries := client.NewQueryClient(dispatcher)
	call := func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		_, name, ok := strings.Cut(op, " ")
		if !ok {
			return nil, errors.New("invalid SDK operation")
		}
		rendered, err := parser.RenderCall(op, args)
		if err != nil {
			return nil, errors.New("could not prepare the request")
		}
		result, err := queries.ExecuteNamed(ctx, name, rendered)
		if err != nil {
			return nil, publicCallError(err)
		}
		return result.Rows(), nil
	}
	result, err := c.perform(ctx, call, secret)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(result)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// readPeople reads an email-move file, which names people and their addresses:
// only a regular file that its owner alone can read is taken.
func readPeople(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, errors.New("cannot read the people file")
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("the people file must be a regular file readable by its owner alone (chmod 600)")
	}
	people, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read the people file")
	}
	return people, nil
}
