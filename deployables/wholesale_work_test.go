package deployables

import (
	"context"
	"testing"
)

func TestMerchantEvidenceTruncation(t *testing.T) {
	calls := 0
	r := inventoryReader{read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		calls++
		streams := args["streamIds"].([]string)
		if name != "wholesaleProgramEvidence" {
			t.Fatal("unexpected query")
		}
		if streams[0] == "long" {
			rows := make([]map[string]any, 401)
			for i := range rows {
				rows[i] = map[string]any{"streamId": "long", "index": i}
			}
			return rows, nil
		}
		return []map[string]any{{"streamId": "short"}}, nil
	}}
	batch := evidenceBatch{}
	if err := r.evidence(context.Background(), []string{"long", "short"}, batch); err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(batch["short"]) != 1 || len(batch["long"]) != 4 || batch["long"][3]["index"] != 3 {
		t.Fatal("a truncated page hid a neighboring check or retained older history")
	}
	if err := r.evidence(context.Background(), []string{"another"}, batch); err == nil {
		t.Fatal("unrequested stream accepted")
	}
}
