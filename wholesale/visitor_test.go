package wholesale

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
)

// aVisit is the engine as a visitor's post reaches it: it runs the form's builtin on the
// app. The read of number lost shows no row, among those of the settings, the site and its
// organization, and the engine says of the call alone that something could not be read.
type aVisit struct {
	*fakeEngine
	lost, asked int
}

func (e *aVisit) Execute(ctx context.Context, stmt string) (*memql.ExecuteResult, error) {
	if call, ok := strings.CutPrefix(stmt, "builtin "); ok {
		node, err := parser.ParseExpression("builtin " + call)
		if err != nil {
			return nil, err
		}
		p := providerOn(e.fakeEngine)
		p.engine = e
		_, err = p.submitApplication(ctx, node.(*parser.FunctionCallExpr).Args, 0)
		return nil, err
	}
	if strings.HasPrefix(stmt, "query wholesaleSettingsById(") || strings.HasPrefix(stmt, "query siteById(") || strings.HasPrefix(stmt, "query clientAccountById(") {
		if e.asked++; e.asked == e.lost {
			auth.NoteReadFailure(ctx, errors.New("the permissions could not be read"))
			return memql.NewResultWithOutput([]any{}), nil
		}
	}
	return e.fakeEngine.Execute(ctx, stmt)
}

// theVisited is the store's site as the sites node hands it to the form's surface.
func theVisited() shopper.Site {
	return shopper.Site{ID: "v1:deployables:site:" + theSite, OwnerUserID: theOwner, AccountID: theAccount,
		StoreID: theStore, Enabled: true, Host: "shop.example.test"}
}

// visits posts the application form on site as a visitor does, beside the form's own
// fields those of extra, and answers the page the visitor is sent to.
func visits(engine shopper.Executor, site shopper.Site, extra url.Values) string {
	fields := url.Values{"companyName": {"Example Co"}, "applicantName": {"Ada Example"}, "applicantEmail": {"ada@example.test"}}
	for name, values := range extra {
		fields[name] = values
	}
	r := httptest.NewRequest(http.MethodPost, "https://"+site.Host+"/_memql/forms/wholesale/application", strings.NewReader(fields.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h := shopper.Handler{Engine: engine, Limits: shopper.NewLimits(10, 10)}
	h.Serve(w, r, site)
	return w.Header().Get("Location")
}

// Nobody is signed in when a visitor applies, and whoever set the site up may have left.
// So what a post needs read and written is the app's own work: nothing is asked in the name
// of the site's owner, whose record the application stays on.
func TestAVisitorsApplicationIsTheAppsOwnWork(t *testing.T) {
	f := open(t)
	if to := visits(&aVisit{fakeEngine: f}, theVisited(), nil); to != "/wholesale/thank-you" {
		t.Fatalf("the visitor is sent to %q", to)
	}
	for _, c := range f.calls {
		if got := actorOf(c.ctx); got != "system:wholesale:checks" {
			t.Errorf("%q ran as %q, want the app itself", c.stmt, got)
		}
	}
	w := f.only(t, "createApplicationRow")
	if w.args["ownerUserId"] != theOwner || w.args["accountId"] != theAccount || w.args["siteId"] != theSite || w.args["storeId"] != theStore {
		t.Errorf("written as %v, want on the record of the site's owner, for the site, its store and its organization", w.args)
	}
	if got, _ := w.ctx.Value(permitKey{}).(permit); got != (permit{mutation: "createApplicationRow", concept: applicationConcept, id: w.args["applicationId"].(string)}) {
		t.Errorf("written under the permit %+v, want the one for this application alone", got)
	}
}

// As the app sees every row, the app holds a post to the site it arrived on: a store whose
// program is another organization's, a site that is somebody else's by now and an
// organization that has ended take none, and the visitor is told what a closed store says.
func TestAVisitorAppliesToTheSitesOwnStoreAlone(t *testing.T) {
	anothers := openSettings()
	anothers["accountId"] = "v1:accounts:account:client-b"
	handedOn := aSite()
	handedOn["ownerUserId"] = "v1:identity:user:owner-b"
	for name, change := range map[string]func(f *fakeEngine){
		"a store of another organization": func(f *fakeEngine) {
			delete(f.pages, rendered(t, "query wholesaleSettingsById", settingsOf(theStore)))
			f.answer(t, "wholesaleSettingsById", settingsOf(theStore), anothers)
		},
		"a site with another owner by now": func(f *fakeEngine) {
			delete(f.pages, rendered(t, "query siteById", siteArgs(theSite)))
			f.answer(t, "siteById", siteArgs(theSite), handedOn)
		},
		"an organization that has ended": func(f *fakeEngine) {
			f.pages[theOrganizationsRead] = []*memql.ExecuteResult{memql.NewResultWithOutput([]any{
				map[string]any{"id": theAccount, "status": "archived"}})}
		},
		"an organization that is not there": func(f *fakeEngine) { delete(f.pages, theOrganizationsRead) },
	} {
		f := open(t)
		change(f)
		if to := visits(&aVisit{fakeEngine: f}, theVisited(), nil); to != "/wholesale/problem?reason=applications_closed" {
			t.Errorf("%s: the visitor is sent to %q", name, to)
		}
		f.noWrite(t, name)
	}
}

// Anybody can reach the builtin without a form, and without a sign-in. Such a call is no
// visitor's post, whatever it says of itself.
func TestACallOfNobodyIsNoVisitorsPost(t *testing.T) {
	f := open(t)
	_, err := providerOn(f).submitApplication(aVisitor(), posted("sub-1"), 0)
	closed(t, "a call without a sign-in and without a form", err)
	f.noWrite(t, "a call without a sign-in and without a form")
}

// A visitor's application is stored with everything they sent, or they are told that it
// failed. While the store's settings, the site or its organization cannot be read nobody is told that the store takes no
// applications, and none is stored without the answers to the store's own questions: the
// visitor could not send them again, as a second post of an address is not written.
func TestAVisitorsApplicationIsNotDecidedByWhatCouldNotBeRead(t *testing.T) {
	withMasterKey(t)
	optional := asStored(t, map[string]any{"name": "notes", "maxLength": 10}, map[string]any{"name": "taxId", "maxLength": 20, "sealed": true})
	const reads = 5 // the form's own questions, whether the store is open, the site, its organization, whose store it is
	for lost := 0; lost <= reads; lost++ {
		e := &aVisit{fakeEngine: declaring(t, optional), lost: lost}
		to := visits(e, theVisited(), url.Values{"notes": {"by post"}, "taxId": {sealedValue}})
		if e.asked < max(lost, 1) || lost == 0 && e.asked != reads {
			t.Fatalf("%d of these reads were made", e.asked)
		}
		if lost > 0 {
			if to != "/wholesale/problem?reason=failed" {
				t.Errorf("with read %d lost the visitor is sent to %q", lost, to)
			}
			e.noWrite(t, "a post while something could not be read")
			continue
		}
		if to != "/wholesale/thank-you" {
			t.Fatalf("the visitor is sent to %q", to)
		}
		if row := e.only(t, "createApplicationRow").args; row["details"] == nil || row["sealedDetails"] == nil {
			t.Errorf("stored without what the visitor answered: %v", row)
		}
	}
}

// The team and the applicants are written to long after whoever chose it has
// gone, so the engine first asks whether the caller may leave something that lasts.
func TestWhatKeepsWritingIsAskedAboutItsCaller(t *testing.T) {
	var lasting []string
	for _, c := range providerOn(open(t)).Capabilities() {
		if c.Outlasts {
			lasting = append(lasting, c.Name)
		}
	}
	slices.Sort(lasting)
	if want := []string{"sendApplicantEmail", "setWholesaleEmails", "setWholesaleTeam"}; !slices.Equal(lasting, want) {
		t.Errorf("asked about their caller: %v, want %v", lasting, want)
	}
}
