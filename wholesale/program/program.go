// Package program shares merchant policy and evidence rules between the
// generated review and the wholesale application that enforces the decision.
package program

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/OS/wholesale/decisions"
)

const Concept = "v1:wholesale:wholesaleProgramEvent"

// Applicant is who an acceptance is recorded by. The person who accepts has no
// user of the instance: what is known of them is on the event (Assent).
const Applicant = "applicant"

type Scope struct{ Account, Site, Store, Owner string }
type Event struct {
	ID, Action, By, At, Version, Document, Digest, Reference, Basis, TermsHash, MapHash string
	Number                                                                              int
	Assent
}

// Assent is what an applicant gave and the server saw when they accepted the
// terms and the MAP policy through the link they were emailed: the name they
// signed with, the statement they agreed to, when their link was issued, and
// the address and the browser the request came from.
type Assent struct{ SignedName, Statement, LinkIssued, Address, Agent string }

// valid reports whether an acceptance can be recorded from it. The address and
// the browser are what the request happened to say, so either may be missing.
func (a Assent) valid() bool {
	_, err := time.Parse(time.RFC3339Nano, a.LinkIssued)
	return err == nil && ValidStatement(a.Statement) && strings.TrimSpace(a.SignedName) != "" && line(a.SignedName, 120) && line(a.Address, 64) && line(a.Agent, 512)
}

// ValidStatement reports whether a sentence can be put to an applicant to accept.
func ValidStatement(text string) bool { return strings.TrimSpace(text) != "" && line(text, 1000) }

// line reports whether a value is one line that shows all it holds.
func line(value string, most int) bool {
	return len(value) <= most && utf8.ValidString(value) && !strings.Contains(value, "\n") && !strings.ContainsFunc(value, hidden)
}

type Review struct {
	Scope
	Application, Decision, Position                       string
	Terms, Map, Price, Rule, Follow, Check, Contact, Work Event
	Access                                                decisions.Status
	History                                               []Event
	// Cut: a stream whose earlier entries the page lists holds more than are read.
	Cut bool
}

var (
	id      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	label   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._()-]{0,59}$`)
	ref     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	digest  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	invalid = errors.New("unavailable wholesale program")
)

func Digest(body string) string    { return fmt.Sprintf("%x", sha256.Sum256([]byte(body))) }
func hash(fields ...string) string { return Digest(strings.Join(fields, "\x00")) }
func qualified(value, prefix string) bool {
	suffix, ok := strings.CutPrefix(value, prefix+":")
	return ok && id.MatchString(suffix)
}

// Bound verifies all three rows against the production binding. A preview
// binding cannot authorize policy changes or decisions.
func (s Scope) Bound(site, settings, application map[string]any, id string) bool {
	binding, _ := site["binding"].(map[string]any)
	belongs := func(row map[string]any) bool {
		return row["accountId"] == s.Account && row["siteId"] == s.Site && row["storeId"] == s.Store && row["ownerUserId"] == s.Owner
	}
	return site["id"] == "v1:deployables:site:"+s.Site && site["status"] != "archived" && site["accountId"] == s.Account &&
		strings.TrimPrefix(text(site, "ownerUserId"), "v1:identity:user:") == strings.TrimPrefix(s.Owner, "v1:identity:user:") &&
		strings.TrimPrefix(text(binding, "storeId"), "v1:deployables:store:") == s.Store &&
		settings["id"] == "v1:wholesale:wholesaleSettings:"+s.Store && belongs(settings) &&
		((id == "" && application == nil) || (id != "" && application["id"] == "v1:wholesale:application:"+id && belongs(application)))
}

// MaxDocument is the most a merchant document holds, in bytes. Each is read,
// checked and hashed again, in up to four versions, for every application the
// work list goes through, and the merchant's page carries the current ones whole.
const MaxDocument = 32 << 10

// DocumentText is a document as it is saved: its lines end with \n, whatever the
// file it came from ends them with, and no space surrounds it.
func DocumentText(raw string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(raw, "\ufeff"), "\r\n", "\n"))
}

// hidden is a character a document may not hold: one that nobody sees, which
// could make the text say something else than it shows.
func hidden(r rune) bool {
	if r < 0x7f {
		return r < ' ' && r != '\n'
	}
	return r == utf8.RuneError || unicode.IsOneOf([]*unicode.RangeTable{unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp}, r)
}

// DocumentFault says what keeps a version of a document from being saved, or "".
func DocumentFault(version, text string) string {
	switch {
	case !label.MatchString(version) || version != strings.TrimSpace(version):
		return "a version's label is up to 60 letters, digits, spaces and . _ ( ) -, and begins with a letter or a digit"
	case text == "":
		return "the document is empty"
	case len(text) > MaxDocument:
		return fmt.Sprintf("the document is %d bytes long, and at most %d fit", len(text), MaxDocument)
	case text != strings.TrimSpace(text):
		return "the document begins or ends with a space"
	case !utf8.ValidString(text):
		return "the document is not UTF-8 text"
	}
	if at := strings.IndexFunc(text, hidden); at >= 0 {
		return fmt.Sprintf("line %d of the document holds a tab or another character that does not show", 1+strings.Count(text[:at], "\n"))
	}
	return ""
}

func ValidInput(op, version, text, reference string) bool {
	switch op {
	case "publishTerms", "publishMapPolicy", "publishPriceSheet":
		return reference == "" && DocumentFault(version, text) == ""
	case "recordTerms", "recordSignedTerms", "recordFollowUp", "followUpFailed":
		return version == "" && text == "" && ref.MatchString(reference)
	case "requireTerms", "requireSignedTerms", "waiveTerms", "enableFollowUp", "disableFollowUp", "suppressNotice",
		"prepareGrant", "prepareRemoval", "prepareTermsNotice", "prepareApprovalNotice", "prepareRejectionNotice", "prepareRevocationNotice", "withdrawTask":
		return version == "" && text == "" && reference == ""
	}
	return false
}

func (v Review) Basis(action string) string {
	documents := hash(v.Terms.ID, v.Terms.Digest, v.Map.ID, v.Map.Digest)
	if topic(action) == "work" {
		return v.taskBasis(action)
	}
	if topic(action) == "verification" {
		return documents
	}
	if v.Decision != "Submitted" {
		documents = ""
	}
	return hash(v.Application, v.Position, v.Decision, documents)
}

func (v Review) Waiting() bool {
	if v.Decision != "Submitted" || !v.Required() {
		return false
	}
	verified := v.Check.Action == "recordSignedTerms" || v.Rule.Action == "requireTerms"
	return !verified || !v.Checked()
}

// Checked reports whether the terms and the MAP policy as they are now were
// checked by staff or accepted by the applicant.
func (v Review) Checked() bool {
	return topic(v.Check.Action) == "verification" && v.Check.Basis == v.Basis("recordTerms")
}

func (v Review) Required() bool {
	return v.Rule.Action == "requireTerms" || v.Rule.Action == "requireSignedTerms"
}

func (v Review) Allows(action string) bool {
	if v.Application == "" {
		switch action {
		case "publishTerms", "publishMapPolicy", "publishPriceSheet":
			return true
		case "requireTerms", "requireSignedTerms":
			return v.Rule.Action != action && v.Terms.ID != "" && v.Map.ID != ""
		case "waiveTerms":
			return v.Required()
		case "enableFollowUp":
			return v.Follow.Action != "enableFollowUp"
		case "disableFollowUp":
			return v.Follow.Action == "enableFollowUp"
		}
		return false
	}
	switch action {
	case "recordTerms":
		return v.Waiting() && v.Rule.Action == "requireTerms"
	case "recordSignedTerms":
		return v.Waiting()
	case "withdrawTask":
		_, ok := v.Prepared()
		return ok
	case "prepareGrant", "prepareRemoval", "prepareTermsNotice", "prepareApprovalNotice", "prepareRejectionNotice", "prepareRevocationNotice":
		return v.nextTask() == action && (v.Work.Action != action || v.Work.Basis != v.taskBasis(action))
	case "suppressNotice":
		switch v.nextTask() {
		case "prepareTermsNotice", "prepareApprovalNotice", "prepareRejectionNotice", "prepareRevocationNotice":
			return true
		}
	case "recordFollowUp", "followUpFailed":
		return v.Follow.Action == "enableFollowUp" && (v.Waiting() || v.Decision != "Submitted") &&
			(v.Contact.Basis != v.Basis(action) || v.Contact.Action != "recordFollowUp" && v.Contact.Action != "suppressNotice")
	}
	return false
}

func topic(action string) string {
	switch action {
	case "publishTerms":
		return "terms"
	case "publishMapPolicy":
		return "map"
	case "publishPriceSheet":
		return "price"
	case "requireTerms", "requireSignedTerms", "waiveTerms":
		return "rule"
	case "enableFollowUp", "disableFollowUp":
		return "follow"
	case "recordTerms", "recordSignedTerms", "acceptTerms":
		return "verification"
	case "recordFollowUp", "followUpFailed", "suppressNotice":
		return "contact"
	case "prepareGrant", "prepareRemoval", "prepareTermsNotice", "prepareApprovalNotice", "prepareRejectionNotice", "prepareRevocationNotice", "withdrawTask":
		return "work"
	}
	return ""
}

func (v *Review) streams() map[string]*Event {
	streams := map[string]*Event{"terms": &v.Terms, "map": &v.Map, "price": &v.Price, "rule": &v.Rule, "follow": &v.Follow}
	if v.Application != "" {
		streams["work"] = &v.Work
		streams["verification"] = &v.Check
		streams["contact"] = &v.Contact
	}
	return streams
}

func (v Review) scope(kind string) (string, string) {
	app := ""
	if kind == "verification" || kind == "contact" || kind == "work" {
		app = v.Application
	}
	return hash("wholesale", v.Account, v.Site, v.Store, app, kind), app
}

// EvidenceStreams names the three application-specific streams for a bounded
// merchant batch. Read still validates every event against its exact scope.
func (s Scope) EvidenceStreams(application string) []string {
	v := Review{Scope: s, Application: application}
	check, _ := v.scope("verification")
	contact, _ := v.scope("contact")
	work, _ := v.scope("work")
	return []string{check, contact, work}
}

func key(stream string, n int) string { return fmt.Sprintf("%s-%09d", stream, n) }
func (v Review) Next() []string {
	var ids []string
	for kind, e := range v.streams() {
		stream, _ := v.scope(kind)
		ids = append(ids, key(stream, e.Number+1))
	}
	return ids
}

// Bind confirmation to the exact settings, application, decision position,
// document versions and evidence visible to the actor.
func (v Review) Revision(actor string, siteAt, settingsAt, applicationAt time.Time) string {
	return hash(v.Account, v.Site, v.Store, v.Owner, actor, v.Application, v.Decision, v.Position,
		siteAt.UTC().Format(time.RFC3339Nano), settingsAt.UTC().Format(time.RFC3339Nano), applicationAt.UTC().Format(time.RFC3339Nano),
		v.Terms.ID, v.Map.ID, v.Price.ID, v.Rule.ID, v.Follow.ID, v.Check.ID, v.Contact.ID, v.Work.ID)
}

func (v Review) Append(action, version, text, reference, actor string, at time.Time) (map[string]any, error) {
	if !v.Allows(action) || !ValidInput(action, version, text, reference) || !qualified(actor, "v1:identity:user") || at.IsZero() {
		return nil, invalid
	}
	return v.entry(action, version, text, reference, actor, Assent{}, at)
}

// Accept is the entry of the applicant's own acceptance of the terms and the MAP
// policy as they are now. It is no merchant's action (Allows): only the holder of
// the link the applicant was emailed may add it, while the application waits for
// a decision and nothing covers these documents yet.
func (v Review) Accept(assent Assent, at time.Time) (map[string]any, error) {
	if v.Application == "" || v.Decision != "Submitted" || v.Terms.ID == "" || v.Map.ID == "" || v.Checked() || !assent.valid() || at.IsZero() {
		return nil, invalid
	}
	assent.LinkIssued = instant(assent.LinkIssued)
	row, err := v.entry("acceptTerms", "", "", "", Applicant, assent, at)
	if err != nil {
		return nil, err
	}
	row["signedName"], row["statement"], row["linkIssuedAt"] = assent.SignedName, assent.Statement, assent.LinkIssued
	row["clientAddress"], row["userAgent"] = assent.Address, assent.Agent
	return row, nil
}

// attested reports whether an entry carries a digest over all it says.
func attested(action string) bool { return action == "recordSignedTerms" || action == "acceptTerms" }

// entry is the row of the next entry of an action's stream.
func (v Review) entry(action, version, text, reference, actor string, assent Assent, at time.Time) (map[string]any, error) {
	kind := topic(action)
	// Use the same timestamp precision when reading back the attestation.
	if attested(action) {
		at = at.UTC().Truncate(time.Microsecond)
	}
	stream, app := v.scope(kind)
	current := v.streams()[kind]
	n := current.Number + 1
	row := map[string]any{
		"eventId": key(stream, n), "accountId": v.Account, "siteId": v.Site, "storeId": v.Store, "ownerUserId": v.Owner,
		"operation": action, "streamId": stream, "position": fmt.Sprintf("%09d", n),
		"recordedBy": actor, "recordedAt": at.UTC().Format(time.RFC3339Nano),
	}
	if app != "" {
		row["applicationId"], row["basis"] = app, v.Basis(action)
		if reference != "" {
			row["evidenceKey"] = reference
		}
		if attested(action) {
			row["digest"] = v.attestation(Event{ID: Concept + ":" + key(stream, n), Basis: v.Basis(action), Reference: reference, By: actor, At: at.UTC().Format(time.RFC3339Nano), TermsHash: v.Terms.Digest, MapHash: v.Map.Digest, Assent: assent})
		}
		if kind == "verification" {
			row["termsHash"], row["mapHash"] = v.Terms.Digest, v.Map.Digest
		}
	}
	if text != "" {
		if current.Version == version || current.Digest == Digest(text) {
			return nil, invalid
		}
		row["versionKey"], row["documentKey"], row["digest"] = version, text, Digest(text)
	}
	return row, nil
}

// admissible reports whether an entry holds what its action takes, by who may
// take it: an acceptance is the applicant's, and every other entry a person's of
// the merchant.
func (e Event) admissible() bool {
	if e.Action == "acceptTerms" {
		return e.By == Applicant && e.Assent.valid() && e.Version == "" && e.Document == "" && e.Reference == ""
	}
	return qualified(e.By, "v1:identity:user") && e.Assent == Assent{} && ValidInput(e.Action, e.Version, e.Document, e.Reference)
}

func text(row map[string]any, k string) string { s, _ := row[k].(string); return s }

// Read the latest four immutable entries of each authorized stream. Ordering
// uses the fixed-width position, independent of write time or clock skew.
func Read(scope Scope, application, decision, position string, read func(string) ([]map[string]any, error)) (Review, error) {
	if !qualified(scope.Account, "v1:accounts:account") || !id.MatchString(scope.Store) || !id.MatchString(scope.Site) || !qualified(scope.Owner, "v1:identity:user") ||
		application != "" && (!id.MatchString(application) || decision == "" || position == "") {
		return Review{}, invalid
	}
	v := Review{Scope: scope, Application: application, Decision: decision, Position: position}
	streams := v.streams()
	for _, kind := range []string{"terms", "map", "price", "rule", "follow", "verification", "contact", "work"} {
		dst := streams[kind]
		if dst == nil {
			continue
		}
		stream, app := v.scope(kind)
		rows, err := read(stream)
		if err != nil {
			return Review{}, err
		}
		if len(rows) > 4 {
			return Review{}, invalid
		}
		for i, row := range rows {
			e := Event{ID: text(row, "id"), Action: text(row, "operation"), By: text(row, "recordedBy"), At: text(row, "recordedAt"),
				Version: text(row, "versionKey"), Document: text(row, "documentKey"), Digest: text(row, "digest"), Reference: text(row, "evidenceKey"),
				Basis: text(row, "basis"), TermsHash: text(row, "termsHash"), MapHash: text(row, "mapHash"),
				Assent: Assent{text(row, "signedName"), text(row, "statement"), text(row, "linkIssuedAt"), text(row, "clientAddress"), text(row, "userAgent")}}
			n, err := strconv.Atoi(text(row, "position"))
			_, dateErr := time.Parse(time.RFC3339Nano, e.At)
			if err != nil || n < 1 || n >= 999999999 || i == 0 && len(rows) != min(4, n) || text(row, "position") != fmt.Sprintf("%09d", n) || i > 0 && n != dst.Number-i ||
				e.ID != Concept+":"+key(stream, n) || text(row, "streamId") != stream || text(row, "applicationId") != app || row["siteId"] != scope.Site ||
				row["accountId"] != scope.Account || row["storeId"] != scope.Store || row["ownerUserId"] != scope.Owner ||
				dateErr != nil || topic(e.Action) != kind || !e.admissible() ||
				(e.Document != "" && e.Digest != Digest(e.Document)) || (app != "" && !digest.MatchString(e.Basis)) ||
				(kind == "verification" && (!digest.MatchString(e.TermsHash) || !digest.MatchString(e.MapHash))) {
				return Review{}, invalid
			}
			if attested(e.Action) && (e.Digest != v.attestation(e) || e.Basis == "") {
				return Review{}, invalid
			}
			e.Number = n
			if i == 0 {
				*dst = e
			} else if app != "" || e.Document != "" {
				v.History = append(v.History, e)
			}
		}
		if dst.Number > len(rows) && (app != "" || dst.Document != "") {
			v.Cut = true
		}
	}
	if v.Required() && (v.Terms.ID == "" || v.Map.ID == "") {
		return Review{}, invalid
	}
	if topic(v.Check.Action) == "verification" && v.Check.Basis == v.Basis("recordTerms") && (v.Check.TermsHash != v.Terms.Digest || v.Check.MapHash != v.Map.Digest) {
		return Review{}, invalid
	}
	return v, nil
}
