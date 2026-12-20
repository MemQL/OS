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
)

const Concept = "v1:wholesale:wholesaleProgramEvent"

type Scope struct{ Account, Site, Store, Owner string }
type Event struct {
	ID, Action, By, At, Version, Document, Digest, Reference, Basis, TermsHash, MapHash string
	Number                                                                              int
}
type Review struct {
	Scope
	Application, Decision, Position                 string
	Terms, Map, Price, Rule, Follow, Check, Contact Event
	History                                         []Event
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

func ValidInput(op, version, text, reference string) bool {
	switch op {
	case "publishTerms", "publishMapPolicy", "publishPriceSheet":
		if reference != "" || !label.MatchString(version) || version != strings.TrimSpace(version) || text == "" || len(text) > 4096 || !utf8.ValidString(text) || text != strings.TrimSpace(text) {
			return false
		}
		return strings.IndexFunc(text, func(r rune) bool {
			return r != '\n' && (r == utf8.RuneError || unicode.IsOneOf([]*unicode.RangeTable{unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp}, r))
		}) < 0
	case "recordTerms", "recordFollowUp", "followUpFailed":
		return version == "" && text == "" && ref.MatchString(reference)
	case "requireTerms", "waiveTerms", "enableFollowUp", "disableFollowUp":
		return version == "" && text == "" && reference == ""
	}
	return false
}

func (v Review) Basis(action string) string {
	documents := hash(v.Terms.ID, v.Terms.Digest, v.Map.ID, v.Map.Digest)
	if action == "recordTerms" {
		return documents
	}
	if v.Decision != "Submitted" {
		documents = ""
	}
	return hash(v.Application, v.Position, v.Decision, documents)
}

func (v Review) Waiting() bool {
	return v.Decision == "Submitted" && v.Rule.Action == "requireTerms" &&
		(v.Check.Action != "recordTerms" || v.Check.Basis != v.Basis("recordTerms"))
}

func (v Review) Allows(action string) bool {
	if v.Application == "" {
		switch action {
		case "publishTerms", "publishMapPolicy", "publishPriceSheet":
			return true
		case "requireTerms":
			return v.Rule.Action != "requireTerms" && v.Terms.ID != "" && v.Map.ID != ""
		case "waiveTerms":
			return v.Rule.Action == "requireTerms"
		case "enableFollowUp":
			return v.Follow.Action != "enableFollowUp"
		case "disableFollowUp":
			return v.Follow.Action == "enableFollowUp"
		}
		return false
	}
	switch action {
	case "recordTerms":
		return v.Waiting()
	case "recordFollowUp", "followUpFailed":
		return v.Follow.Action == "enableFollowUp" && (v.Waiting() || v.Decision != "Submitted") &&
			(v.Contact.Action != "recordFollowUp" || v.Contact.Basis != v.Basis(action))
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
	case "requireTerms", "waiveTerms":
		return "rule"
	case "enableFollowUp", "disableFollowUp":
		return "follow"
	case "recordTerms":
		return "verification"
	case "recordFollowUp", "followUpFailed":
		return "contact"
	}
	return ""
}

func (v *Review) streams() map[string]*Event {
	streams := map[string]*Event{"terms": &v.Terms, "map": &v.Map, "price": &v.Price, "rule": &v.Rule, "follow": &v.Follow}
	if v.Application != "" {
		delete(streams, "price")
		streams["verification"] = &v.Check
		streams["contact"] = &v.Contact
	}
	return streams
}

func (v Review) scope(kind string) (string, string) {
	app := ""
	if kind == "verification" || kind == "contact" {
		app = v.Application
	}
	return hash("wholesale", v.Account, v.Site, v.Store, app, kind), app
}

// EvidenceStreams names the two application-specific streams for a bounded
// merchant batch. Read still validates every event against its exact scope.
func (s Scope) EvidenceStreams(application string) []string {
	v := Review{Scope: s, Application: application}
	check, _ := v.scope("verification")
	contact, _ := v.scope("contact")
	return []string{check, contact}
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
		v.Terms.ID, v.Map.ID, v.Price.ID, v.Rule.ID, v.Follow.ID, v.Check.ID, v.Contact.ID)
}

func (v Review) Append(action, version, text, reference, actor string, at time.Time) (map[string]any, error) {
	if !v.Allows(action) || !ValidInput(action, version, text, reference) || !qualified(actor, "v1:identity:user") || at.IsZero() {
		return nil, invalid
	}
	kind := topic(action)
	stream, app := v.scope(kind)
	current := v.streams()[kind]
	n := current.Number + 1
	row := map[string]any{
		"eventId": key(stream, n), "accountId": v.Account, "siteId": v.Site, "storeId": v.Store, "ownerUserId": v.Owner,
		"operation": action, "streamId": stream, "position": fmt.Sprintf("%09d", n),
		"recordedBy": actor, "recordedAt": at.UTC().Format(time.RFC3339Nano),
	}
	if app != "" {
		row["applicationId"], row["evidenceKey"], row["basis"] = app, reference, v.Basis(action)
		if action == "recordTerms" {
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
	for _, kind := range []string{"terms", "map", "price", "rule", "follow", "verification", "contact"} {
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
				Basis: text(row, "basis"), TermsHash: text(row, "termsHash"), MapHash: text(row, "mapHash")}
			n, err := strconv.Atoi(text(row, "position"))
			_, dateErr := time.Parse(time.RFC3339Nano, e.At)
			if err != nil || n < 1 || n >= 999999999 || i == 0 && len(rows) != min(4, n) || text(row, "position") != fmt.Sprintf("%09d", n) || i > 0 && n != dst.Number-i ||
				e.ID != Concept+":"+key(stream, n) || text(row, "streamId") != stream || text(row, "applicationId") != app || row["siteId"] != scope.Site ||
				row["accountId"] != scope.Account || row["storeId"] != scope.Store || row["ownerUserId"] != scope.Owner ||
				!qualified(e.By, "v1:identity:user") || dateErr != nil || topic(e.Action) != kind || !ValidInput(e.Action, e.Version, e.Document, e.Reference) ||
				(e.Document != "" && e.Digest != Digest(e.Document)) || (app != "" && !digest.MatchString(e.Basis)) ||
				(kind == "verification" && (!digest.MatchString(e.TermsHash) || !digest.MatchString(e.MapHash))) {
				return Review{}, invalid
			}
			e.Number = n
			if i == 0 {
				*dst = e
			} else if app != "" || e.Document != "" {
				v.History = append(v.History, e)
			}
		}
	}
	if v.Rule.Action == "requireTerms" && (v.Terms.ID == "" || v.Map.ID == "") {
		return Review{}, invalid
	}
	if v.Check.Action == "recordTerms" && v.Check.Basis == v.Basis("recordTerms") && (v.Check.TermsHash != v.Terms.Digest || v.Check.MapHash != v.Map.Digest) {
		return Review{}, invalid
	}
	return v, nil
}
