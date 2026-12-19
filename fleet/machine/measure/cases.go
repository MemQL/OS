package measure

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/MemQL/OS/fleet/machine/contract"
)

var id = regexp.MustCompile("^[a-z][a-z0-9-]*$")

// LoadCases checks the entire suite before the first call.
func LoadCases(files fs.FS, dir string) ([]Case, error) {
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Case
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := path.Join(dir, e.Name())
		raw, err := fs.ReadFile(files, name)
		if err != nil {
			return nil, err
		}
		if err := contract.UniqueJSON(raw); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		var c Case
		if err = d.Decode(&c); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if d.Decode(new(any)) != io.EOF {
			return nil, fmt.Errorf("%s: data after case", name)
		}
		if err = c.check(); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if seen[c.ID] {
			return nil, fmt.Errorf("%s: repeated id %s", name, c.ID)
		}
		seen[c.ID] = true
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no cases in %s", dir)
	}
	return out, nil
}
func (c Case) check() error {
	r := c.Request
	switch {
	case c.Format != Format:
		return fmt.Errorf("unsupported format %d", c.Format)
	case !id.MatchString(c.ID):
		return fmt.Errorf("invalid id")
	case !id.MatchString(c.Kind):
		return fmt.Errorf("invalid kind")
	case !id.MatchString(c.Judge.Name):
		return fmt.Errorf("invalid judge")
	case c.Says == "" || r.Purpose == "" || r.Reference == "":
		return fmt.Errorf("missing description, purpose or reference")
	case r.AnswerWithin < 1 || r.AnswerWithin > 600:
		return fmt.Errorf("answerWithin must be 1 to 600")
	case r.Size != "small" && r.Size != "medium" && r.Size != "large":
		return fmt.Errorf("invalid size")
	case r.Machines != "own" && r.Machines != "any":
		return fmt.Errorf("invalid machines")
	case len(r.Messages) == 0:
		return fmt.Errorf("no message")
	}
	for _, m := range r.Messages {
		if m.Role != "system" && m.Role != "assistant" && m.Role != "user" {
			return fmt.Errorf("invalid role")
		}
		if strings.TrimSpace(m.Text) == "" {
			return fmt.Errorf("no text")
		}
	}
	if data, _ := json.Marshal(r.Messages); len(data) > MaxMessagesBytes {
		return fmt.Errorf("messages exceed %d", MaxMessagesBytes)
	}
	return CheckSchema(r.Schema)
}

// CheckSchema rejects schemas outside the shared language.
func CheckSchema(raw []byte) error { _, err := contract.Compile(raw); return err }
