package commercecli

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/license"
	_ "github.com/MemQL/OS/commerceapp"
)

// The reader stops while the instance does not have Commerce, and goes on by itself.
func TestTheReaderGoesByTheLicense(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	settings := license.Settings{URL: "https://licensor.example.test", Instance: strings.Repeat("i", 22), Keys: license.Keys{"one": public}}
	number := int64(0)
	says := func(apps ...string) string {
		number++
		return license.Sign(license.Key{Name: "one", Private: private}, license.License{Licensor: "Example", Instance: settings.Instance, Number: number, Zone: "UTC",
			Stages: []license.Stage{{From: "2026-01-01", Apps: []string{"commerce"}}, {From: "2026-01-02", Apps: apps}}})
	}
	status, text, asked := http.StatusOK, says("commerce"), 0
	var lost error
	reads := 0
	var said []string
	var log bytes.Buffer
	p, undo := permitOf(settings, exchangeTest(func(r *http.Request) (*http.Response, error) {
		asked++
		said = append(said, r.Header.Get(license.NumberHeader))
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(text)), Request: r}, lost
	}))
	t.Cleanup(undo)
	pass := func() time.Duration {
		return p.pass(t.Context(), &log, func() error { reads++; return nil })
	}
	pass()
	pass()
	if reads != 2 || asked != 2 {
		t.Fatalf("with the app: %d reads, the licensor was asked %d times", reads, asked)
	}
	text, p.next = says(), time.Time{}
	if wait := pass(); reads != 2 || wait > betweenReads || !strings.Contains(log.String(), "does not have Commerce") {
		t.Errorf("without it: %d reads, the next in %v, it said %q", reads, wait, log.String())
	}
	// A licensor that does not answer changes nothing.
	lost, p.next = errors.New("no line"), time.Time{}
	if pass(); reads != 2 {
		t.Error("it reads because the licensor is silent")
	}
	lost, text, p.next = nil, says("commerce"), time.Time{}
	if pass(); reads != 3 {
		t.Error("it does not go on by itself")
	}
	status, p.next = http.StatusNotFound, time.Time{}
	if pass(); reads != 4 {
		t.Error("an answer without a license ends the one it has")
	}
	// Each time it says which license it goes by, as a node does, and the first one at once.
	if strings.Join(said, " ") != " 1 1 2 2 3" {
		t.Errorf("it said that it has %q", said)
	}
}

func TestTheReaderReadsWithoutALicensor(t *testing.T) {
	p, undo := permitOf(license.Settings{}, exchangeTest(func(*http.Request) (*http.Response, error) {
		t.Error("somebody was asked")
		return nil, errors.New("nobody is there")
	}))
	defer undo()
	reads := 0
	var log bytes.Buffer
	if wait := p.pass(t.Context(), &log, func() error { reads++; return nil }); reads != 1 || wait != betweenReads || auth.LicensorNamed() {
		t.Errorf("%d reads, the next in %v", reads, wait)
	}
	if wait := p.pass(t.Context(), &log, func() error { return invalid }); wait != time.Minute || !strings.Contains(log.String(), "Previous snapshot retained") {
		t.Errorf("a read failed, and the next is in %v", wait)
	}
}
