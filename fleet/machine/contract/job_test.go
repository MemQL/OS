package contract

import (
	"strings"
	"testing"
)

func some(n int, run ...string) []Step {
	list := []Step{}
	for i := range n {
		list = append(list, Step{Name: "check." + string(rune('a'+i)), Run: run})
	}
	return list
}

// What a workbench is asked to do is short, named and plain, wherever it comes from.
func TestTheCommandsOfAJob(t *testing.T) {
	sh := []string{"/bin/sh", "-c", "true"}
	for name, c := range map[string]struct {
		steps []Step
		ok    bool
	}{
		"one":               {some(1, sh...), true},
		"twenty":            {some(20, sh...), true},
		"none":              {nil, false},
		"too many":          {some(21, sh...), false},
		"twice one name":    {append(some(1, sh...), some(1, sh...)...), false},
		"without a name":    {[]Step{{Run: sh}}, false},
		"a name with words": {[]Step{{Name: "a b", Run: sh}}, false},
		"nothing to run":    {some(1), false},
		"an empty program":  {some(1, "", "x"), false},
		"a NUL":             {some(1, "sh", "a\x00b"), false},
		"not UTF-8":         {some(1, "sh", "\xff"), false},
		"too long":          {some(1, "sh", strings.Repeat("x", MaxCommandBytes)), false},
		"together too long": {some(9, "sh", strings.Repeat("x", MaxCommandBytes-10)), false},
		"its own limit":     {[]Step{{Name: "a", Run: sh, Seconds: 600}}, true},
		"beyond the job's":  {[]Step{{Name: "a", Run: sh, Seconds: 601}}, false},
		"less than nothing": {[]Step{{Name: "a", Run: sh, Seconds: -1}}, false},
	} {
		if PlainSteps(c.steps) != c.ok {
			t.Errorf("%s: %v", name, !c.ok)
		}
	}
}

// A machine cannot say more than the commands it was given can have come to.
func TestWhatAMachineSaysOfAJob(t *testing.T) {
	asked := some(3, "true")
	passed, failed := Done{State: Passed}, Done{State: Failed, Exit: 1, Output: "no\n"}
	for name, c := range map[string]struct {
		done []Done
		ok   bool
	}{
		"all passed":             {[]Done{passed, passed, passed}, true},
		"the second failed":      {[]Done{passed, failed}, true},
		"one took too long":      {[]Done{{State: TimedOut, Seconds: 600}}, true},
		"it went on afterwards":  {[]Done{failed, passed, passed}, false},
		"it stopped by itself":   {[]Done{passed}, false},
		"nothing":                {nil, false},
		"more than was asked":    {[]Done{passed, passed, passed, passed}, false},
		"passed with a code":     {[]Done{{State: Passed, Exit: 3}}, false},
		"failed without one":     {[]Done{{State: Failed}}, false},
		"an unknown word":        {[]Done{{State: "fine"}}, false},
		"longer than a job":      {[]Done{{State: Failed, Exit: 1, Seconds: 700}}, false},
		"too much of one":        {[]Done{{State: Failed, Exit: 1, Output: strings.Repeat("x", MaxOutputBytes+1)}}, false},
		"too much of one passed": {[]Done{{State: Passed, Output: strings.Repeat("x", MaxPassedBytes+1)}, passed, passed}, false},
		"what is not UTF-8":      {[]Done{{State: Failed, Exit: 1, Output: "\xff"}}, false},
		"a code nothing ends in": {[]Done{{State: Failed, Exit: 70000}}, false},
	} {
		if PlainDone(asked, c.done) != c.ok {
			t.Errorf("%s: %v", name, !c.ok)
		}
	}
}
