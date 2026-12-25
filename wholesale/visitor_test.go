package wholesale

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
)

// aVisit is the engine as a visitor's post reaches it: it runs the form's builtin on the
// app. The settings' read of number lost shows no row, as the engine shows none while it
// cannot read what the site's owner may see, and it says so of the call alone.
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
	if strings.HasPrefix(stmt, "query wholesaleSettingsById(") {
		if e.asked++; e.asked == e.lost {
			auth.NoteReadFailure(ctx, errors.New("the permissions could not be read"))
			return memql.NewResultWithOutput([]any{}), nil
		}
	}
	return e.fakeEngine.Execute(ctx, stmt)
}

// A visitor's application is stored with everything they sent, or they are told that it
// failed. While the store's settings cannot be read nobody is told that the store takes no
// applications, and none is stored without the answers to the store's own questions: the
// visitor could not send them again, as a second post of an address is not written.
func TestAVisitorsApplicationIsNotDecidedByWhatCouldNotBeRead(t *testing.T) {
	withMasterKey(t)
	optional := asStored(t, map[string]any{"name": "notes", "maxLength": 10}, map[string]any{"name": "taxId", "maxLength": 20, "sealed": true})
	site := shopper.Site{ID: "v1:deployables:site:" + theSite, OwnerUserID: theOwner, AccountID: theAccount, StoreID: theStore, Enabled: true, Host: "shop.example.test"}
	const reads = 3 // the form's own questions, whether the store is open, whose store it is
	for lost := 0; lost <= reads; lost++ {
		e := &aVisit{fakeEngine: declaring(t, optional), lost: lost}
		h := shopper.Handler{Engine: e, Limits: shopper.NewLimits(10, 10)}
		r := httptest.NewRequest(http.MethodPost, "https://"+site.Host+"/_memql/forms/wholesale/application", strings.NewReader(url.Values{
			"companyName": {"Example Co"}, "applicantName": {"Ada Example"}, "applicantEmail": {"ada@example.test"}, "notes": {"by post"}, "taxId": {sealedValue}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.Serve(w, r, site)
		if e.asked < max(lost, 1) || lost == 0 && e.asked != reads {
			t.Fatalf("the settings were read %d times", e.asked)
		}
		to := w.Header().Get("Location")
		if lost > 0 {
			if to != "/wholesale/problem?reason=failed" {
				t.Errorf("with read %d of the settings lost the visitor is sent to %q", lost, to)
			}
			e.noWrite(t, "a post while the settings could not be read")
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
