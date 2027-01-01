package contract

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// job.go -- what a workbench is asked to do, and what it says of it.

const (
	MaxSteps        = 20
	MaxCommandBytes = 8 << 10  // one command, with all of its words
	maxJobBytes     = 32 << 10 // the commands of a job together
	MaxFilesBytes   = 16 << 20 // the packed files of a job
	MaxOutputBytes  = 64 << 10 // of the command that failed
	MaxPassedBytes  = 4 << 10  // of one that passed
	MaxJobSeconds   = 600
)

// Step is one command of a job. It starts in a workbench of its own that has the
// files of the job and nothing of the command before it. Run is the program and its
// words, and no shell reads them unless it is the program. Without Seconds it may
// take what is left of the job's time.
type Step struct {
	Name    string   `json:"name"`
	Run     []string `json:"run"`
	Seconds int      `json:"seconds,omitempty"`
}

// Job is what a machine gets. Files is how large the packed files are, and Sum their
// SHA-256 in hexadecimal digits. Without files there is none.
type Job struct {
	Steps []Step `json:"steps"`
	Files int64  `json:"files,omitempty"`
	Sum   string `json:"sum,omitempty"`
}

// How a command ended.
const (
	Passed   = "passed"
	Failed   = "failed"    // it ended with another code than 0
	TimedOut = "timed_out" // it was stopped
)

// Done is how one command ended. Output is what it wrote, and Cut is whether it wrote
// more than that. The beginning is what is left out then.
type Done struct {
	State   string  `json:"state"`
	Exit    int     `json:"exit,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
	Output  string  `json:"output,omitempty"`
	Cut     bool    `json:"cut,omitempty"`
}

var (
	stepName = regexp.MustCompile(`\A[a-z0-9][a-z0-9._-]{0,89}\z`)
	sum      = regexp.MustCompile(`\A[0-9a-f]{64}\z`)
)

// PlainSteps is whether a job can have these commands.
func PlainSteps(steps []Step) bool {
	if len(steps) == 0 || len(steps) > MaxSteps {
		return false
	}
	seen, all := map[string]bool{}, 0
	for _, s := range steps {
		if !stepName.MatchString(s.Name) || seen[s.Name] || len(s.Run) == 0 || s.Run[0] == "" || s.Seconds < 0 || s.Seconds > MaxJobSeconds {
			return false
		}
		seen[s.Name] = true
		size := 0
		for _, word := range s.Run {
			if !utf8.ValidString(word) || strings.ContainsRune(word, 0) {
				return false
			}
			size += len(word) + 1
		}
		all += size
		if size > MaxCommandBytes || all > maxJobBytes {
			return false
		}
	}
	return true
}

// Plain is whether a machine can be given the job.
func (j Job) Plain() bool {
	return PlainSteps(j.Steps) && j.Files >= 0 && j.Files <= MaxFilesBytes && (j.Files == 0) == (j.Sum == "") && (j.Sum == "" || sum.MatchString(j.Sum))
}

// PlainDone is whether these commands can have ended so. The first that does not pass
// is the last one that runs.
func PlainDone(steps []Step, done []Done) bool {
	if len(done) == 0 || len(done) > len(steps) {
		return false
	}
	for i, d := range done {
		last := i == len(done)-1
		switch d.State {
		case Passed:
			if len(d.Output) > MaxPassedBytes || d.Exit != 0 || last && len(done) != len(steps) {
				return false
			}
		case Failed:
			if d.Exit == 0 || !last {
				return false
			}
		case TimedOut:
			if d.Exit != 0 || !last {
				return false
			}
		default:
			return false
		}
		// The end of a command that ran as long as it could comes a little later.
		if d.Exit < -255 || d.Exit > 255 || !(d.Seconds >= 0 && d.Seconds <= MaxJobSeconds+60) || len(d.Output) > MaxOutputBytes || !utf8.ValidString(d.Output) {
			return false
		}
	}
	return true
}
