package contract

import (
	"regexp"
	"slices"
	"unicode/utf8"
)

// Where something can go wrong while a machine is set up.
const (
	StepScript    = "script" // before the program is there
	StepCheck     = "check"
	StepKeep      = "keep" // the key, the settings, the start at login
	StepOllama    = "ollama"
	StepModel     = "model"
	StepTest      = "test" // no model answers as it should
	StepDocker    = "docker"
	StepWorkbench = "workbench"
)

var steps = []string{StepScript, StepCheck, StepKeep, StepOllama, StepModel, StepTest, StepDocker, StepWorkbench}

// IsReference is whether this is a reference as an instance makes them, by which
// whoever looks after it finds in its log what went wrong. The form is the
// Engine's, which this program holds nothing of.
func IsReference(s string) bool { return reference.MatchString(s) }

var reference = regexp.MustCompile(`^ERR-[0-9a-f]{32}\z`)

// MaxDetail is how long the detail of a trouble is at most, in bytes.
const MaxDetail = 3000

// Report is what a machine tells its instance when something went wrong that
// nobody expected. The instance writes it into its log under a reference, and the
// person sees nothing but that. The program has taken the names of the person's
// folders out of Detail. Chip and Release are empty as long as it does not know
// them.
type Report struct {
	Step    string `json:"step"`
	System  string `json:"system"`
	Chip    string `json:"chip,omitempty"`
	Release string `json:"release,omitempty"`
	Version string `json:"version"`
	Detail  string `json:"detail"`
}

// Plain is whether it can be written into a log: in the words of this package, and
// a detail that is no longer than it may be.
func (r Report) Plain() bool {
	return slices.Contains(steps, r.Step) && slices.Contains(Systems, r.System) && (r.Chip == "" || plainChip(r.Chip)) &&
		(r.Release == "" || plainSystem(r.Release)) && plainVersion.MatchString(r.Version) && len(r.Detail) <= MaxDetail && utf8.ValidString(r.Detail)
}
