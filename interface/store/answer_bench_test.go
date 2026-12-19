package store

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	webapp "github.com/MemQL/OS/interface/web/app"
)

// benchShell is the page's handler over a fixture whose primary account
// offers the eight built-in kits.
func benchShell(b *testing.B) http.Handler {
	b.Helper()
	f := newFixture(&testing.T{})
	f.brands.docs[primaryAccount] = builtinDoc(&testing.T{})
	p, _ := shellPlaceFor("sites", testSignIn, "example.test")
	return newShell(p, f.s, webapp.Source(), slog.New(slog.DiscardHandler))
}

// benchAnswer measures one GET of the target, the handler alone, with the
// Accept-Encoding given (a browser asks "gzip, deflate, br").
func benchAnswer(b *testing.B, target, encodings string) {
	h := benchShell(b)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Accept-Encoding", encodings)
	h.ServeHTTP(httptest.NewRecorder(), req) // the first answer may fill what is kept
	b.ReportAllocs()
	for b.Loop() {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			b.Fatalf("status %d", w.Code)
		}
	}
}

const benchView = "/_interface/view?screen=identity/sign-in&look=paper&kit=lagoon&density=roomy&way=split"

func BenchmarkWelcomeAnswer(b *testing.B) { benchAnswer(b, "/_interface/welcome", "gzip, deflate, br") }

func BenchmarkViewAnswer(b *testing.B) { benchAnswer(b, benchView, "gzip, deflate, br") }

// The view uncompressed: what an answer cost before gzip was offered.
func BenchmarkViewAnswerPlain(b *testing.B) { benchAnswer(b, benchView, "identity") }
