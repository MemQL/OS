package shopper

import (
	"net/http"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/internal/licensetest"
)

// Without its app a form sends the visitor to its own page with the reason, a read says it, and
// neither runs anything. What a live website shows goes on, and so does everything while nothing
// is decided.
func TestAFormSaysThatItIsClosed(t *testing.T) {
	h, exec := fixture(t)
	auth.RegisterPermissions("reviews", auth.Licensed, auth.Permission{ID: "decide", Says: "Decide", For: auth.ForTeam, Money: auth.NotMoney,
		Opens: []auth.VerbResource{{Verb: "execute", Resource: "app:reviews/decide"}}})
	auth.RegisterBundle("trade", "reviews")
	t.Cleanup(func() { auth.UnregisterPermissions("reviews"); auth.UnregisterBundle("trade") })
	fields := []Field{{Name: "productHandle", Required: true, MaxLength: 200}}
	RegisterRead(Read{App: "reviews", Name: "draft", Construct: "reviewsDraft", Kind: KindBuiltin, Fields: fields, Private: true})
	RegisterRead(Read{App: "reviews", Name: "shown", Construct: "reviewsShown", Kind: KindQuery, Fields: fields, Stays: true})
	const draft, shown = "/_memql/reads/reviews/draft?productHandle=boot", "/_memql/reads/reviews/shown?productHandle=boot"

	license := licensetest.Names(t)
	assertRedirect(t, post(h, readySite(), reviewForm, goodReview), "/reviews/problem", "closed")
	// What was sent plays no part.
	assertRedirect(t, post(h, readySite(), reviewForm, "nothing=right"), "/reviews/problem", "closed")
	if rec := get(h, readySite(), draft); rec.Code != http.StatusUnprocessableEntity || rec.Body.String() != `{"error":"closed"}` || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Errorf("the draft: %d %s %v", rec.Code, rec.Body, rec.Header())
	}
	exec.assertNothingRan(t)
	if rec := get(h, readySite(), shown); rec.Code != http.StatusOK {
		t.Errorf("what the website shows: %d %s", rec.Code, rec.Body)
	}
	// A website that doesn't take forms still looks as if it had none.
	off := readySite()
	off.Enabled = false
	assertPlainNotFound(t, post(h, off, reviewForm, goodReview))

	license.Undecided()
	assertRedirect(t, post(h, readySite(), reviewForm, goodReview), "/reviews/thanks", "")
	license.Change("trade")
	assertRedirect(t, post(h, readySite(), reviewForm, goodReview), "/reviews/thanks", "")
}
