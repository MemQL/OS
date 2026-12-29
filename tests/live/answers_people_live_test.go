//go:build live

package live

// answers_people_live_test.go -- who is asked in answers_live_test.go where roles decide: one person for every
// pair of a role on the instance and a place in the organization, and beside them the others
// for whom a rule of its own holds. Each comes as people do, by the calls and pages that a
// real instance has for it.

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
)

// An asker is somebody who is asked everything. Those of a pair are written as their role on
// the instance and, in brackets, the first letter of their place in the organization, with -
// for none: Developer[M] is a Developer of the instance who is a Member of the organization.
// Client[M] is a Member of the open client company, and of nothing else.
type asker struct {
	name      string
	like      string // the one who gets the same, but for what is special about this one
	home      string // the account they are in, where that is not the organization
	stray     bool   // has no place in that account
	at        string // the account that they have chosen for their session, where they have
	comes     func(t *testing.T, w *answering) *livePerson
	assistant bool // asks through the door for assistants
	money     bool // is told of sums, where places decide
	outside   bool // has no place where places decide, and is refused everything but what the file says
	shut      bool // is kept out: no connection opens for them
	// what they lose while they are connected, which they had when they came
	loses []string
}

// The roles on the instance and the places in the organization, highest first, with the word
// that the calls have for each.
var (
	instanceRoles = []struct{ name, word string }{{"Owner", "owner"}, {"Developer", "developer"}, {"Admin", "admin"}, {"Member", "user"}, {"Viewer", "viewer"}}
	places        = []struct{ letter, word string }{{"O", "owner"}, {"D", "developer"}, {"A", "admin"}, {"M", "member"}, {"V", "viewer"}, {"-", ""}}
)

// askers are all of them, in the order in which the file names them.
func askers() []asker {
	if auth.PlacesDecide() {
		return askersByPlace()
	}
	return askersByRole()
}

func askersByRole() (out []asker) {
	for _, role := range instanceRoles {
		for _, place := range places {
			out = append(out, asker{name: role.name + "[" + place.letter + "]", stray: place.word == "", comes: func(t *testing.T, w *answering) *livePerson {
				return w.comesAs(t, role.word, place.word)
			}})
		}
	}
	return append(out,
		asker{name: "Client[O]", home: openClient, comes: func(t *testing.T, w *answering) *livePerson { return w.people[aClientOwners] }},
		asker{name: "Client[D]", home: openClient, comes: func(t *testing.T, w *answering) *livePerson {
			p := w.joinsClient(t, openClient, "asker", "member")
			w.isInTheClient(t, p, "developer") // which only its owner can give
			return p
		}},
		asker{name: "Client[A]", home: openClient, comes: func(t *testing.T, w *answering) *livePerson { return w.joinsClient(t, openClient, "asker", "admin") }},
		asker{name: "Client[M]", home: openClient, comes: func(t *testing.T, w *answering) *livePerson { return w.people[aClientPersons] }},
		asker{name: "Client[V]", home: openClient, comes: func(t *testing.T, w *answering) *livePerson { return w.joinsClient(t, openClient, "asker", "viewer") }},
		asker{name: "Closed client[O]", home: closedClient, comes: func(t *testing.T, w *answering) *livePerson { return w.people[aClosedOwners] }},
		asker{name: "Closed client[M]", home: closedClient, comes: func(t *testing.T, w *answering) *livePerson { return w.people[aClosedPersons] }},
		asker{name: "the Owner in Client[M]", like: "Owner[-]", stray: true, comes: func(t *testing.T, w *answering) *livePerson {
			w.isInTheClient(t, w.owner, "member")
			return w.owner
		}},
		asker{name: "a Developer in Client[D]", like: "Developer[D]", comes: func(t *testing.T, w *answering) *livePerson { return w.isInBoth(t, "developer") }},
		asker{name: "a Developer in Client[M]", like: "Developer[D]", comes: func(t *testing.T, w *answering) *livePerson { return w.isInBoth(t, "member") }},
		// Their session is in the client company, as when somebody has chosen it in the apps.
		asker{name: "the Owner at Client[M]", like: "the Owner in Client[M]", stray: true, at: openClient, comes: func(t *testing.T, w *answering) *livePerson {
			w.isInTheClient(t, w.owner, "member")
			return w.owner
		}},
		asker{name: "a Developer at Client[D]", like: "a Developer in Client[D]", at: openClient, comes: func(t *testing.T, w *answering) *livePerson { return w.isInBoth(t, "developer") }},
		asker{name: "a removed Developer", like: "Developer[-]", stray: true, comes: func(t *testing.T, w *answering) *livePerson { return w.leaves(t, "developer") }},
		asker{name: "a removed Member", like: "Member[-]", stray: true, comes: func(t *testing.T, w *answering) *livePerson { return w.leaves(t, "user") }},
		asker{name: "a Developer denied Campaigns", like: "Developer[D]", comes: func(t *testing.T, w *answering) *livePerson {
			p := w.joins(t, "asker", "developer", "developer")
			for _, right := range []struct{ verb, resource string }{{"read", "app:campaigns"}, {"execute", "app:campaigns/write"}, {"execute", "app:campaigns/send"}, {"execute", "app:campaigns/set-up"}} {
				w.does(t, w.owner, "builtin grantSet", fm{"subjectKind": "user", "subjectId": p.id, "verb": right.verb, "resourceType": right.resource, "effect": "deny"})
			}
			return p
		}},
		asker{name: "a Member allowed Campaigns", like: "Member[M]", comes: func(t *testing.T, w *answering) *livePerson {
			p := w.joins(t, "asker", "user", "member")
			for _, right := range []struct{ verb, resource string }{{"read", "app:campaigns"}, {"execute", "app:campaigns/write"}, {"execute", "app:campaigns/send"}, {"execute", "app:campaigns/set-up"}} {
				w.does(t, w.owner, "builtin grantSet", fm{"subjectKind": "user", "subjectId": p.id, "verb": right.verb, "resourceType": right.resource, "effect": "allow"})
			}
			return p
		}},
		asker{name: "a badge of the Owner", like: "Member[M]", comes: func(t *testing.T, w *answering) *livePerson { return w.showsABadge(t) }},
		asker{name: "an assistant of the Owner", assistant: true, comes: func(t *testing.T, w *answering) *livePerson { return w.hasAnAssistant(t, w.owner) }},
		asker{name: "an assistant of a Member", assistant: true, comes: func(t *testing.T, w *answering) *livePerson {
			return w.hasAnAssistant(t, w.joins(t, "asker", "user", "member"))
		}},
		asker{name: "a Developer on the list for the sales", like: "Developer[D]", comes: func(t *testing.T, w *answering) *livePerson {
			p := w.joins(t, "asker", "developer", "developer")
			t.Setenv("MEMQL_COMMERCE_READERS_SHA256", fmt.Sprintf("%x", sha256.Sum256([]byte("self/"+p.id))))
			return p
		}},
		asker{name: "a visitor", comes: func(*testing.T, *answering) *livePerson { return nil }}, // who has not signed in
	)
}

// comesAs has somebody come with a role on the instance and a place in the organization. The
// two owners are there, and somebody else is made.
func (w *answering) comesAs(t *testing.T, role, place string) *livePerson {
	t.Helper()
	switch {
	case role == "owner" && place == "owner":
		w.handsOver(t, w.heir, w.owner, "owner@example.test", "First")
		w.people[theOrgOwners] = w.owner
		return w.owner
	case role == "owner":
		if place != "" {
			giveRole(t, w.ctx, w.heir, w.owner.id, place)
		}
		return w.owner
	case place == "owner":
		w.changesRole(t, w.heir, role)
		return w.heir
	}
	return w.joins(t, "asker", role, place)
}

// changesRole has the owner of the instance change what somebody is on it.
func (w *answering) changesRole(t *testing.T, p *livePerson, role string) {
	t.Helper()
	word := map[string]string{"user": "writer", "viewer": "reader"}[role]
	if word == "" {
		word = role
	}
	if says := w.tells(w.owner, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_SetUserRole{SetUserRole: &memqlv1.SetUserRoleRequest{UserId: p.id, Role: word}}}); !says.GetOk() {
		t.Fatalf("%s for the Organization Owner: %v", role, says)
	}
	w.again(t, p)
}

// tells sends one request of those that look after people and the instance's sign-in.
func (w *answering) tells(p *livePerson, request *memqlv1.IdentityAdminMsg) *memqlv1.IdentityAdminResult {
	w.words++
	request.RequestId = fmt.Sprint("request-", w.words)
	reply, err := p.conn.Dispatcher().SendAndWait(w.ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: request}})
	if err != nil {
		return &memqlv1.IdentityAdminResult{ErrorMessage: err.Error()}
	}
	return reply.GetIdentityAdminResult()
}

// leaves has somebody join the organization, and be removed from it.
func (w *answering) leaves(t *testing.T, role string) *livePerson {
	t.Helper()
	p := w.joins(t, "asker", role, "member")
	w.changesPlaces(t, w.heir, "self", fm{"operation": "members", "remove": true, "userIds": []any{p.id}})
	return p
}

// isInBoth has a Developer of the organization join a client company too, with that place.
func (w *answering) isInBoth(t *testing.T, place string) *livePerson {
	t.Helper()
	p := w.joins(t, "asker", "developer", "developer")
	w.isInTheClient(t, p, place)
	return p
}

// isInTheClient has the owner of the open client company give somebody a place there.
func (w *answering) isInTheClient(t *testing.T, p *livePerson, place string) {
	t.Helper()
	w.changesPlaces(t, w.people[aClientOwners], openClient, fm{"operation": "members", "role": place, "userIds": []any{p.id}})
}

// showsABadge has the owner of the instance show their badge at the terminal of a Member.
func (w *answering) showsABadge(t *testing.T) *livePerson {
	t.Helper()
	terminal := w.joins(t, "terminal", "user", "member")
	reply, err := w.owner.conn.Dispatcher().SendAndWait(w.ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_CreateBadge{CreateBadge: &memqlv1.CreateBadgeMsg{RequestId: "badge", BadgeId: "answers-badge", Label: "Badge"}}})
	if err != nil || !reply.GetCreateBadgeResult().GetSuccess() {
		t.Fatalf("a badge for the Instance Owner: %v %v", reply.GetCreateBadgeResult(), err)
	}
	return &livePerson{id: w.owner.id, token: w.badgeAt(t, terminal)}
}

// badgeAt is the token of whoever shows the badge at this terminal.
func (w *answering) badgeAt(t *testing.T, terminal *livePerson) string {
	t.Helper()
	answer := pageRequest{method: http.MethodPost, address: w.signIn, host: identityHost, path: "/auth/badge/grant", authorization: "Bearer " + terminal.token, body: fm{"badgeId": "answers-badge"}}.send(t, w.ctx)
	var grant struct{ AccessToken string }
	if answer.status == http.StatusOK {
		mustJSON(t, answer.body, &grant)
	}
	if grant.AccessToken == "" {
		t.Fatalf("the badge at the terminal: %s", said(answer))
	}
	connectionSecret("badge", grant.AccessToken)
	return grant.AccessToken
}

// hasAnAssistant has somebody connect an assistant, which then asks for them.
func (w *answering) hasAnAssistant(t *testing.T, p *livePerson) *livePerson {
	t.Helper()
	access, _ := connectAssistant(t, w.ctx, p)
	return &livePerson{id: p.id, token: access}
}
