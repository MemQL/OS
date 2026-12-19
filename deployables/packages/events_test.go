package packages

import (
	"strings"
	"testing"
)

func TestBuildTraceIsBoundedAndClosed(t *testing.T) {
	ctx, trace := WithTrace(t.Context())
	Note(ctx, "unrecognized")
	for range 40 {
		Note(ctx, "build")
	}
	trace.Write([]byte("npm error private ERE"))
	trace.Write([]byte("SOLVE\n" + strings.Repeat("p", 5000) + "\nerror TS2300: private"))
	got := trace.Text()
	if strings.Count(got, "\n") != 15 || strings.Contains(got, "private") || !strings.HasSuffix(got, "conflict\ntypescript") {
		t.Fatal("missing or unsafe diagnostics")
	}
}
