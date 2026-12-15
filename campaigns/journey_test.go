package campaigns

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"
)

func TestJourneyEnrollmentIDIsTheSourcesFormula(t *testing.T) {
	joined := time.Date(2026, 12, 1, 10, 0, 0, 500000000, time.UTC)
	sum := sha256.Sum256([]byte("campaign-journey-enrollment\x00j1\x00r1\x002026-12-01T10:00:00.5Z"))
	want := hex.EncodeToString(sum[:])
	if got := journeyEnrollmentID("j1", "r1", joined); got != want {
		t.Errorf("the run of j1 for r1 joined at %s is %s, want %s", joined.Format(time.RFC3339Nano), got, want)
	}
	if got := journeyEnrollmentID("v1:campaigns:journey:j1", "v1:campaigns:recipient:r1", joined); got != want {
		t.Errorf("canonical ids give %s, want the bare ids' %s", got, want)
	}
	elsewhere := joined.In(time.FixedZone("UTC-7", -7*60*60))
	if got := journeyEnrollmentID("j1", "r1", elsewhere); got != want {
		t.Errorf("the same instant written as %s gives %s, want its UTC instant's %s", elsewhere.Format(time.RFC3339Nano), got, want)
	}
}
