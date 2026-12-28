package deployables

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// No right stands above the calls behind the reviews, so their handlers are all that holds them: a
// call that no website made is refused before the reviews are asked, whoever makes it.
func TestTheReviewCallsAreForAWebsitesVisitorsAlone(t *testing.T) {
	t.Setenv("MEMQL_PRODUCT_REVIEWS", "on")
	t.Setenv("MEMQL_REVIEW_LINKS", "on")
	p := &publisher{reviewDB: func() *sql.DB { t.Error("asked the reviews for a call that no website made"); return nil }}
	owner := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "v1:identity:user:owner", Role: auth.RoleOwner})
	for name, call := range map[string]func(context.Context, map[string]any, int) ([]memorynodes.MemoryNode, error){
		"publishedProductReviews": p.publishedReviews, "reviewsDraftFromLink": p.reviewLink(false), "reviewsSubmitFromLink": p.reviewLink(true),
	} {
		for who, ctx := range map[string]context.Context{"whoever owns the instance": owner, "nobody": auth.ContextWithAnonymousActor(context.Background()), "the server": auth.ContextWithInternalOrigin(context.Background())} {
			if out, err := call(ctx, map[string]any{"siteId": "", "storeId": "", "productHandle": "item"}, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) || out != nil {
				t.Errorf("%s called %s by itself: %v, %v", who, name, out, err)
			}
		}
	}
}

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

// A person who decides by command reads what each reason means in the manual,
// so the manual says it in the words the server shows.
func TestManualExplainsEveryReviewReason(t *testing.T) {
	manual, err := os.ReadFile("management.md")
	if err != nil {
		t.Fatal(err)
	}
	for code, meaning := range reviewReason {
		if row := "| `" + code + "` | " + meaning + " |"; !strings.Contains(string(manual), row) {
			t.Errorf("management.md has no row %q", row)
		}
	}
}
