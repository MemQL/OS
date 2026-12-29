//go:build live

package live

// answers_kinds_live_test.go -- the questions of answers_live_test.go about every kind of
// record: what of it somebody reads with a statement of their own, and whether they can make
// one, change one and put one away.

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/MemQL/Engine/component/language/parser"
)

// written is how a client writes a record of a kind that is not for the server alone: what a
// change of it says, what one that is put away says, where the kind has that, and what a new
// one says otherwise than the records here, where nil leaves the field to the server. Nothing
// deletes a record.
type written struct{ changed, ended, made fm }

var writtenByClients = map[string]written{
	"v1:cluster:database":         {changed: fm{"engineVersion": "{word}"}},
	"v1:cluster:identityProvider": {changed: fm{"name": "{word}"}},
	"v1:cluster:node":             {changed: fm{"region": "{word}"}},
	"v1:cluster:nodeType":         {changed: fm{"description": "{word}"}},
	"v1:common:attachment":        {changed: fm{"summary": "{word}"}},
	"v1:deployables:customDomain": {changed: fm{"failureDetail": "{word}"}, ended: fm{"status": "removing"}},
	"v1:deployables:package": {changed: fm{"repoRef": "second"}, ended: fm{"status": "archived"},
		made: fm{"deployedVersion": nil, "latestKnownVersion": nil, "credentialId": credentialKind + ":{own " + credentialKind + "}"}},
	"v1:deployables:site":             {changed: fm{"shopperForms": false}, ended: fm{"status": "archived", "deleted": true}, made: fm{"packageId": nil, "packageDeployableName": nil}},
	"v1:deployables:sitePreviewGrant": {changed: fm{"previewStoreId": "{word}"}, ended: fm{"revokedAt": aTime}},
	"v1:deployables:store":            {changed: fm{"isDevelopment": true}},
	"v1:identity:account":             {changed: fm{"description": "{word}"}, ended: fm{"status": "archived", "archivedAt": aTime}},
	"v1:pipelines:sourceCredential":   {changed: fm{"label": "{word}"}, ended: fm{"status": "revoked", "revokedAt": aTime}},
	"v1:platform:globalSecret":        {changed: fm{"description": "{word}"}, ended: fm{"active": false}},
	"v1:platform:partitionSecret":     {changed: fm{"description": "{word}"}, ended: fm{"active": false}},
	"v1:platform:inboundRequest":      {changed: fm{"lastError": "{word}"}},
	"v1:platform:outboundRequest":     {changed: fm{"subject": "{word}"}},
}

// ofKinds are the questions about every kind of record. Of one that the server alone writes, it
// is asked once whether somebody makes or changes one all the same.
func (w *answering) ofKinds(t *testing.T, p *livePerson) (out []question) {
	t.Helper()
	writes := func(kind, id string, fields fm) answered {
		payload, _ := json.Marshal(fields)
		got := w.asks(p, "insert", fmt.Sprintf("insert(%s, id=%s, payload=%s)", parser.QuoteString(kind), parser.QuoteString(id), payload))
		got.body = "" // a record is sent whole, so what comes back says nothing new
		return got
	}
	for _, c := range w.kinds {
		out = append(out, question{text: "read " + c.Name, about: []string{""}, asks: func(string) answered {
			return w.asks(p, "read", fmt.Sprintf(`sort(paginate(concept==%s, 500), "createdAt", "asc")`, parser.QuoteString(c.Name)))
		}})
		how, may := writtenByClients[c.Name]
		if may == c.ServerWritten {
			t.Errorf("%s: writtenByClients has the kinds that a client may write, and how. ServerWritten is %v", c.Name, c.ServerWritten)
		}
		makes := func(whose string) answered {
			one := &held{kind: c.Name, whose: whose, word: w.newWord()}
			fields := maps.Clone(w.fieldsOf(one))
			for name, value := range how.made {
				if fields[name] = w.fills(value, one); value == nil {
					delete(fields, name)
				}
			}
			return writes(c.Name, one.word, fields)
		}
		changes := func(whose string, says fm) answered {
			one := w.filled(w.records[c.Name][whose])
			fields := maps.Clone(one.fields)
			maps.Copy(fields, w.fills(says, &held{whose: whose, word: w.newWord()}).(fm))
			return writes(c.Name, one.id, fields)
		}
		var there []string
		for _, sort := range sortsHere() {
			if one := w.records[c.Name][sort]; one != nil && one.whose == sort {
				there = append(there, sort)
			}
		}
		if !may {
			out = append(out, question{text: "make or change " + c.Name, about: w.sortsOf(c)[:1], asks: func(whose string) answered {
				if got := makes(whose); got.refused != theServers || there == nil {
					return got
				}
				return changes(there[0], fm{})
			}})
			continue
		}
		out = append(out, question{text: "make " + c.Name, about: w.sortsOf(c), asks: makes},
			question{text: "change " + c.Name, about: there, asks: func(whose string) answered { return changes(whose, how.changed) }})
		if how.ended != nil {
			still := slices.DeleteFunc(slices.Clone(there), func(sort string) bool { // and has not been put away before
				fields := w.filled(w.records[c.Name][sort]).fields
				return !slices.ContainsFunc(inOrder(how.ended), func(name string) bool { return fields[name] != how.ended[name] })
			})
			out = append(out, question{text: "put away " + c.Name, about: still, asks: func(whose string) answered { return changes(whose, how.ended) }})
		}
	}
	for name := range writtenByClients {
		if w.kindNamed(name) == nil {
			t.Errorf("%s: in writtenByClients alone", name)
		}
	}
	return append(out, question{text: "delete a record", about: []string{theirs}, asks: func(whose string) answered {
		return w.asks(p, "delete", fmt.Sprintf("delete(%s, id=%s)", parser.QuoteString(siteKind), parser.QuoteString(w.records[siteKind][whose].id)))
	}})
}

// newWord is one that no record has yet.
func (w *answering) newWord() string {
	w.words++
	return fmt.Sprintf("new%dx", w.words)
}
