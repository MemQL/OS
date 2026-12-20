package deployables

import (
	"database/sql"
	"strings"
	"testing"
	"time"
)

func TestReviewQueueDescriptions(t *testing.T) {
	now := time.Date(2026, 2, 3, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		age  time.Duration
		want string
	}{
		{-time.Minute, "under a minute"},
		{6 * time.Minute, "6 minutes"},
		{time.Hour, "1 hour"},
		{52 * time.Hour, "2 days"},
	} {
		entry := reviewListRow("item", "product", "Title", "waiting", sql.NullInt64{Int64: 4, Valid: true}, now.Add(-c.age), now)
		if entry.ID != "item" || entry.Label != "Title" || !strings.Contains(entry.Note, "product") || !strings.Contains(entry.Note, "4 of 5") || !strings.Contains(entry.Note, c.want) {
			t.Fatal("missing queue context", entry)
		}
	}
	entry := reviewListRow("item", "product", "", "removed", sql.NullInt64{}, now, now)
	if entry.Label != "product" || strings.Contains(entry.Note, "of 5") || !strings.Contains(entry.Note, "removed") || strings.Contains(entry.Note, "Waiting") {
		t.Fatal("misleading fallback", entry)
	}
	for _, state := range []string{"waiting", "published", "declined", "removed"} {
		for _, action := range reviewChoices(state, true) {
			if action.reason != "" && len(reviewReason[action.reason]) < 24 {
				t.Fatal("missing reason guidance", action.reason)
			}
		}
	}
}
