package contract

import (
	"strings"
	"testing"
)

// Every reason has a sentence, on every system, that ends as a sentence does.
func TestEveryReasonHasASentence(t *testing.T) {
	for _, why := range append(append([]string{}, cannot...), waits...) {
		for _, system := range Systems {
			for _, models := range []bool{true, false} {
				if says := Because(system, why, models); !strings.HasSuffix(says, ".") || strings.Contains(says, "  ") {
					t.Errorf("%s on %s: %q", why, system, says)
				}
			}
		}
	}
	if Because(Mac, "something else", true) != "" {
		t.Error("it explains what it does not know")
	}
	// Windows keeps running below when it is shut down, and goes on where it was.
	for _, system := range Systems {
		if says := Because(system, WhyRestart, false); strings.Contains(says, "Shut down") != (system == Windows) {
			t.Errorf("%s: %q", system, says)
		}
	}
}

func TestATroubleReport(t *testing.T) {
	good := Report{Step: StepOllama, System: Windows, Version: "1", Detail: "Ollama ended by itself (exit status 1): …"}
	if !good.Plain() {
		t.Error("refused", good)
	}
	good.Chip, good.Release = "AMD Ryzen 9 7950X", "Windows 11 24H2"
	if !good.Plain() {
		t.Error("refused", good)
	}
	for _, change := range []func(*Report){
		func(r *Report) { r.Step = "money" }, func(r *Report) { r.System = "" }, func(r *Report) { r.Version = "" }, func(r *Report) { r.Chip = "call me" },
		func(r *Report) { r.Release = "Windows 11 <b>" }, func(r *Report) { r.Detail = strings.Repeat("a", MaxDetail+1) }, func(r *Report) { r.Detail = "\xff" },
	} {
		bad := good
		change(&bad)
		if bad.Plain() {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// The Fleet page offers the command where running it again is what helps, and there alone:
// somebody on battery has nothing to repair.
func TestWhereTheCommandHelps(t *testing.T) {
	for _, why := range append(append([]string{WhyProgram, WhyTight, ""}, cannot...), waits...) {
		for _, system := range Systems {
			for _, models := range []bool{true, false} {
				says := strings.Contains(strings.ToLower(Because(system, why, models)), "run the command again")
				if CommandHelps(why, models) != says {
					t.Errorf("%s on %s, models %v: %v, and the sentence says %v", why, system, models, !says, says)
				}
			}
		}
	}
}
