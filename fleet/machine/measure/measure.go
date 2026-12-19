// Package measure asks one model on this machine a set of questions, each
// with a schema, and reports how many answers pass and how long they took:
// with the model not yet loaded (cold) and with it loaded (warm).
//
// The questions are cases, read from files. A case is a call as an instance
// would send it, and the name of a judge. The judges come from whoever asks
// the questions: this package holds none, and knows nothing of what an answer
// is for.
//
// An answer counts when three things hold, and the report tells them apart:
// the call succeeded, the answer fits the schema by this program's own check,
// and the judge found no problem. A judge may also say whether the answer
// does what a good one would, beyond passing.
package measure

import (
	"encoding/json"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// Format is the version of case files and reports this package reads and
// writes.
const Format = 1

// The limits of a call, as the instance holds them.
const (
	MaxMessagesBytes = contract.MaxMessagesBytes
	MaxSchemaBytes   = contract.MaxSchemaBytes
	MaxSchemaLevels  = contract.MaxSchemaLevels
)

// Case is one question, as a file holds it.
type Case struct {
	Format  int      `json:"format"`
	ID      string   `json:"id"`
	Kind    string   `json:"kind"` // the group the report counts it in, such as small or ring
	Says    string   `json:"says"` // what is asked, in a line, for a reader of the report
	Request Request  `json:"request"`
	Judge   JudgeRef `json:"judge"`
}

// Request is the call. A machine acts on the messages, the schema and the
// time; the other fields are the caller's, and are kept so that a case reads
// as the call it stands for.
type Request struct {
	Purpose      string          `json:"purpose"`
	Reference    string          `json:"reference"`
	Messages     []Message       `json:"messages"`
	Schema       json.RawMessage `json:"schema"`
	Size         string          `json:"size"`         // small, medium or large
	Machines     string          `json:"machines"`     // own or any
	AnswerWithin int             `json:"answerWithin"` // seconds
}

// Message is one turn of the call. Role is system, user or assistant.
type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// JudgeRef names the judge of a case, and hands it what it needs to know of
// the case.
type JudgeRef struct {
	Name string          `json:"name"`
	With json.RawMessage `json:"with,omitempty"`
}

// Judge checks one answer that already fits its schema. with is the case's
// own note to the judge.
type Judge func(with json.RawMessage, answer []byte) Verdict

// Verdict is what a judge says of an answer.
type Verdict struct {
	// Problems are the checks the answer fails. None means it passes.
	Problems []Problem
	// Asked means the case has something a good answer does beyond passing,
	// and Did that this answer does it.
	Asked bool
	Did   bool
}

// Problem is one failed check.
type Problem struct {
	Check string `json:"check"` // the name of the check
	Real  bool   `json:"real"`  // the caller's own check, not a stand-in for one not built yet
	Says  string `json:"says"`  // why, in the check's words
}

// Report is one run: one model, every case.
type Report struct {
	Format  int        `json:"format"`
	When    string     `json:"when"` // when the run began
	Machine Machine    `json:"machine"`
	Runtime RuntimeIs  `json:"runtime"`
	Model   Model      `json:"model"`
	Options OptionsIs  `json:"options"`
	Kinds   []KindSums `json:"kinds"`
	Calls   []Call     `json:"calls"`
}

// Machine is the computer the run was on. Whoever starts the run fills it.
type Machine struct {
	Chip        string `json:"chip,omitempty"`
	MemoryBytes int64  `json:"memoryBytes,omitempty"`
	System      string `json:"system,omitempty"`
}

// RuntimeIs names the runtime that answered.
type RuntimeIs struct {
	Name    string `json:"name,omitempty"` // such as ollama
	API     string `json:"api,omitempty"`  // the API the calls were made through
	Version string `json:"version,omitempty"`
}

// Model is what the runtime says of the model.
type Model struct {
	Name         string   `json:"name"`
	Format       string   `json:"format,omitempty"`       // the kind of file, which decides the runner
	Family       string   `json:"family,omitempty"`       // the model's family
	Parameters   string   `json:"parameters,omitempty"`   // such as 4.2B
	Quantization string   `json:"quantization,omitempty"` // such as Q4_K_M
	DiskBytes    int64    `json:"diskBytes,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Loaded       Loaded   `json:"loaded"`
}

// Loaded is what a model takes while it is loaded.
type Loaded struct {
	Bytes         int64  `json:"bytes,omitempty"`         // memory in all
	GraphicsBytes int64  `json:"graphicsBytes,omitempty"` // the part on the graphics processor
	ContextTokens int64  `json:"contextTokens,omitempty"`
	Runner        string `json:"runner,omitempty"` // the part of the runtime that runs it
}

// OptionsIs is how the run was made.
type OptionsIs struct {
	Cold            int   `json:"cold"`
	Warm            int   `json:"warm"`
	ContextTokens   int64 `json:"contextTokens,omitempty"`
	MaxOutputTokens int64 `json:"maxOutputTokens,omitempty"`
	Seed            int64 `json:"seed"`
}

// Call is one answer, or one failure to answer.
type Call struct {
	Case string `json:"case"`
	Kind string `json:"kind"`
	Cold bool   `json:"cold"`
	Pass int    `json:"pass"` // which warm pass; 0 for a cold call

	// By the clock around the call.
	Seconds           float64 `json:"seconds"`
	FirstPieceSeconds float64 `json:"firstPieceSeconds,omitempty"` // until the first piece of the answer was passed on

	// By the runtime, when it says. A time it did not give is 0.
	LoadSeconds     float64 `json:"loadSeconds,omitempty"`
	PromptSeconds   float64 `json:"promptSeconds,omitempty"`
	OutputSeconds   float64 `json:"outputSeconds,omitempty"`
	TokensIn        int64   `json:"tokensIn,omitempty"`
	TokensInCached  int64   `json:"tokensInCached,omitempty"`
	TokensOut       int64   `json:"tokensOut,omitempty"`
	TokensPerSecond float64 `json:"tokensPerSecond,omitempty"` // TokensOut over OutputSeconds
	Finish          string  `json:"finish,omitempty"`
	ModelAnswered   string  `json:"modelAnswered,omitempty"`

	// SchemaInPrompt means the runner did not hold the model to the schema:
	// the schema went into the prompt and the answer was checked afterwards.
	SchemaInPrompt bool `json:"schemaInPrompt,omitempty"`

	Refused       string    `json:"refused,omitempty"` // the word an instance would answer: model_failed or expired
	Error         string    `json:"error,omitempty"`   // why the call failed
	Answer        string    `json:"answer,omitempty"`
	FitsSchema    bool      `json:"fitsSchema"`
	SchemaProblem string    `json:"schemaProblem,omitempty"`
	Problems      []Problem `json:"problems,omitempty"`
	Asked         bool      `json:"asked,omitempty"`
	Did           bool      `json:"did,omitempty"`
	Passed        bool      `json:"passed"`
}

// KindSums sums up the cases of one kind.
type KindSums struct {
	Kind        string `json:"kind"`
	Cases       int    `json:"cases"`
	CasesPassed int    `json:"casesPassed"` // passed on every call
	Asked       int    `json:"asked"`       // cases with something a good answer does
	Did         int    `json:"did"`         // of those, the ones whose every answer did it
	Cold        Times  `json:"cold"`
	Warm        Times  `json:"warm"`
}

// Times are the middle values over some calls: the median, so that one slow
// call does not move them.
type Times struct {
	Calls           int     `json:"calls"`
	Seconds         float64 `json:"seconds"`
	FastestSeconds  float64 `json:"fastestSeconds"`
	SlowestSeconds  float64 `json:"slowestSeconds"`
	LoadSeconds     float64 `json:"loadSeconds"`
	PromptSeconds   float64 `json:"promptSeconds"`
	OutputSeconds   float64 `json:"outputSeconds"`
	TokensIn        float64 `json:"tokensIn"`
	TokensOut       float64 `json:"tokensOut"`
	TokensPerSecond float64 `json:"tokensPerSecond"`
}
