package measure

import (
	"strings"
	"testing"
	"testing/fstest"
)

const orderSchema = `{"type":"object","additionalProperties":false,"required":["order"],"properties":{"order":{"type":"array","maxItems":3,"items":{"type":"string","enum":["a","b","c"]}}}}`

// oneCase is a whole case file, with the part under test swapped in.
func oneCase(id, change string) string {
	c := `{
  "format": 1,
  "id": "` + id + `",
  "kind": "small",
  "says": "Put three things in order.",
  "request": {
    "purpose": "interface.arrange",
    "reference": "screen:example/list",
    "messages": [
      {"role": "system", "text": "You order things."},
      {"role": "user", "text": "a, b and c"}
    ],
    "schema": ` + orderSchema + `,
    "size": "small",
    "machines": "own",
    "answerWithin": 120
  },
  "judge": {"name": "order", "with": {"all": ["a", "b", "c"]}}
}`
	if change == "" {
		return c
	}
	old, new, _ := strings.Cut(change, " => ")
	if !strings.Contains(c, old) {
		panic("oneCase: the file has no " + old)
	}
	return strings.Replace(c, old, new, 1)
}

func TestLoadCases_ReadsEveryFileOfTheFolderInTheOrderOfTheirNames(t *testing.T) {
	files := fstest.MapFS{
		"cases/20-second.json": {Data: []byte(oneCase("second", ""))},
		"cases/10-first.json":  {Data: []byte(oneCase("first", ""))},
		"cases/notes.txt":      {Data: []byte("not a case")},
	}
	cases, err := LoadCases(files, "cases")
	if err != nil {
		t.Fatalf("LoadCases: %v", err)
	}
	if len(cases) != 2 || cases[0].ID != "first" || cases[1].ID != "second" {
		t.Fatalf("cases = %+v, want first then second", cases)
	}
	c := cases[0]
	if c.Kind != "small" || c.Request.Purpose != "interface.arrange" || c.Request.AnswerWithin != 120 ||
		len(c.Request.Messages) != 2 || c.Request.Messages[1].Text != "a, b and c" ||
		c.Judge.Name != "order" || string(c.Judge.With) != `{"all": ["a", "b", "c"]}` {
		t.Errorf("case = %+v", c)
	}
	if string(c.Request.Schema) != orderSchema {
		t.Errorf("schema = %s, want it as the file wrote it", c.Request.Schema)
	}
}

// A case is read strictly. A file that is nearly a case would otherwise be
// measured as something its writer did not mean.
func TestLoadCases_RefusesAFileThatIsNotACase(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"a field it does not know": {`"says":`, `"sayz":`, "unknown field"},
		"another format":           {`"format": 1`, `"format": 2`, "format 2"},
		"an id that is not one":    {`"id": "x"`, `"id": "Not An Id"`, "id"},
		"a kind that is not an id": {`"kind": "small"`, `"kind": "Small Ones"`, "kind"},
		"a role that is none":      {`"role": "user"`, `"role": "tool"`, "role"},
		"a message with no text":   {`"text": "a, b and c"`, `"text": ""`, "no text"},
		"no judge":                 {`"name": "order"`, `"name": ""`, "judge"},
		"no time to answer in":     {`"answerWithin": 120`, `"answerWithin": 0`, "answerWithin"},
		"a size that is none":      {`"size": "small"`, `"size": "tiny"`, "size"},
		"a schema outside the set": {`"maxItems":3,`, ``, "maxItems"},
		"data after the case":      {`"judge": {"name": "order", "with": {"all": ["a", "b", "c"]}}`, `"judge": {"name": "order"}} {"more": 1`, "after"},
	} {
		t.Run(name, func(t *testing.T) {
			files := fstest.MapFS{"cases/x.json": {Data: []byte(oneCase("x", tc.old+" => "+tc.new))}}
			_, err := LoadCases(files, "cases")
			if err == nil {
				t.Fatal("the file was read as a case")
			}
			if !strings.Contains(err.Error(), "x.json") || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want one naming x.json and %q", err, tc.want)
			}
		})
	}
}

func TestLoadCases_RefusesACaseWithNoMessage(t *testing.T) {
	file := oneCase("x", `{"role": "system", "text": "You order things."}, => `)
	file = strings.Replace(file, `{"role": "user", "text": "a, b and c"}`, ``, 1)
	_, err := LoadCases(fstest.MapFS{"cases/x.json": {Data: []byte(file)}}, "cases")
	if err == nil || !strings.Contains(err.Error(), "no message") {
		t.Fatalf("error = %v, want one saying the case has no message", err)
	}
}

func TestLoadCases_RefusesTheSameIDTwice(t *testing.T) {
	files := fstest.MapFS{
		"cases/a.json": {Data: []byte(oneCase("same", ""))},
		"cases/b.json": {Data: []byte(oneCase("same", ""))},
	}
	if _, err := LoadCases(files, "cases"); err == nil || !strings.Contains(err.Error(), "same") {
		t.Fatalf("error = %v, want one naming the id used twice", err)
	}
}

func TestLoadCases_AFolderWithNoCaseIsAnError(t *testing.T) {
	if _, err := LoadCases(fstest.MapFS{"cases/notes.txt": {Data: []byte("x")}}, "cases"); err == nil {
		t.Fatal("a folder with no case was read as a set")
	}
}

// The messages of a call are 32 KiB at most. A case over that would measure
// a call the instance refuses.
func TestLoadCases_RefusesMessagesOverTheLimitOfACall(t *testing.T) {
	long := strings.Repeat("word ", 7000)
	files := fstest.MapFS{"cases/x.json": {Data: []byte(oneCase("x", `"text": "a, b and c" => "text": "`+long+`"`))}}
	if _, err := LoadCases(files, "cases"); err == nil || !strings.Contains(err.Error(), "32768") {
		t.Fatalf("error = %v, want one naming the limit", err)
	}
}
