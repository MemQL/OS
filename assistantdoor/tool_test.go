package assistantdoor

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type readInputs struct {
	Metric string `json:"metric"`
	Limit  int    `json:"limit,omitempty"`
}

// readingDoor is a door with one tool that takes inputs and answers them.
func readingDoor(t *testing.T) *mcp.ClientSession {
	t.Helper()
	d := testDoor(&fakeRunner{})
	d.tools = append(d.tools, newTool(mcp.Tool{Name: "read", Description: "Reads."},
		func(_ context.Context, _ *http.Request, _ app.Assistant, in readInputs) (any, error) {
			if in.Metric == "panic" {
				panic("pq: relation x")
			}
			return in, nil
		}))
	return connect(t, serveDoor(t, d).URL, nil, "")
}

func TestAToolSaysWhatItTakes(t *testing.T) {
	listed, err := readingDoor(t).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 1 || listed.Tools[0].Description != "Reads." {
		t.Fatalf("tools %+v", listed.Tools)
	}
	schema, _ := json.Marshal(listed.Tools[0].InputSchema)
	for _, part := range []string{`"type":"object"`, `"metric":{"type":"string"}`, `"required":["metric"]`} {
		if !strings.Contains(string(schema), part) {
			t.Errorf("want %s in %s", part, schema)
		}
	}
	if listed.Tools[0].OutputSchema != nil {
		t.Error("a tool declares no output, so that the text block is the only copy of an answer")
	}
}

func TestEverythingOfAToolHappensInsideAnswer(t *testing.T) {
	session := readingDoor(t)
	refused := func(inputs string) string {
		return `{"refused":{"code":"invalid_input","message":"Some of what was sent is missing or wrong."` + inputs + `}}`
	}
	for _, tc := range []struct {
		name      string
		arguments any
		want      string
	}{
		{"its inputs", map[string]any{"metric": "up", "limit": 2}, `{"value":{"metric":"up","limit":2}}`},
		{"an input of the wrong kind", map[string]any{"metric": "up", "limit": secret}, refused(`,"inputs":["limit"]`)},
		{"two of the wrong kind", map[string]any{"metric": 7, "limit": secret}, refused(`,"inputs":["limit","metric"]`)},
		{"an input it does not have", map[string]any{"metric": "up", "colour": secret}, refused(`,"inputs":["colour"]`)},
		{"an input under another case", map[string]any{"metric": "up", "Limit": 1}, refused(`,"inputs":["Limit"]`)},
		{"a name that is no name", map[string]any{"metric": "up", secret + " and more": 1, strings.Repeat("a", 5000): 1}, refused("")},
		{"more names than a refusal gives", map[string]any{"metric": "up", "n01": 1, "n02": 1, "n03": 1, "n04": 1, "n05": 1, "n06": 1, "n07": 1, "n08": 1, "n09": 1, "n10": 1, "n11": 1, "n12": 1},
			refused(`,"inputs":["n01","n02","n03","n04","n05","n06","n07","n08","n09","n10"]`)},
		{"a missing input", map[string]any{}, refused(`,"inputs":["metric"]`)},
		{"an input that is null", map[string]any{"metric": nil}, refused(`,"inputs":["metric"]`)},
		{"no arguments at all", nil, refused(`,"inputs":["metric"]`)},
		{"arguments that are no object", secret, refused(`,"inputs":["arguments"]`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read", Arguments: tc.arguments})
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Content[0].(*mcp.TextContent).Text; got != tc.want {
				t.Errorf("answered %s, want %s", got, tc.want)
			}
		})
	}
	t.Run("a panic", func(t *testing.T) {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read", Arguments: map[string]any{"metric": "panic"}})
		if err != nil {
			t.Fatal(err)
		}
		got := result.Content[0].(*mcp.TextContent).Text
		if !result.IsError || reference.FindString(got) == "" || strings.Contains(got, "pq:") {
			t.Errorf("answered %s", got)
		}
	})
}
