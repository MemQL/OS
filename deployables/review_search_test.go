package deployables

import (
	"strings"
	"testing"
)

func TestReviewSearchScope(t *testing.T) {
	const sample = `A "Title" %_ café`
	for _, section := range []string{"reviews", "waitingReviews", "publishedReviews", "reviewLog"} {
		q, err := reviewSearch(section, "", " "+sample+" ")
		if err != nil || q != sample {
			t.Fatal("literal search failed", section)
		}
		if _, err = reviewSearch(section, "detail", sample); err == nil {
			t.Fatal("search allowed on detail")
		}
	}
	for _, bad := range []any{42, strings.Repeat("x", 81), "line\nline", "\u2028", "\u2029", "\x00", "\u202e", "\xff"} {
		if _, err := reviewSearch("reviews", "", bad); err == nil {
			t.Fatal("invalid search accepted")
		}
	}
	if _, err := reviewSearch("applications", "", "value"); err == nil {
		t.Fatal("not a review list")
	}
}

func TestReviewSearchCursor(t *testing.T) {
	f := reviewFilter{"acct", "site", "store", "reviews", "zebra"}
	key := strings.Repeat("x", 128)
	after := f.cursor(key)
	if strings.Contains(after, "zebra") || len(after) > 195 {
		t.Fatal("unexpected cursor")
	}
	if got, err := f.resume(after); err != nil || got != key {
		t.Fatal("round trip failed")
	}
	if got, err := f.resume(""); err != nil || got != "" {
		t.Fatal("first page")
	}
	for _, bad := range []string{key, "f.bad.key", after + "y", strings.TrimSuffix(after, "x") + "a"} {
		if _, err := f.resume(bad); err == nil {
			t.Fatal("cursor drift")
		}
	}
	for _, bad := range []reviewFilter{{"other", "site", "store", "reviews", "zebra"}, {"acct", "other", "store", "reviews", "zebra"}, {"acct", "site", "other", "reviews", "zebra"}, {"acct", "site", "store", "waitingReviews", "zebra"}, {"acct", "site", "store", "reviews", "other"}, {"acct", "site", "store", "reviews", ""}} {
		if _, err := bad.resume(after); err == nil {
			t.Fatal("changed scope")
		}
	}
	f.term = ""
	if got, err := f.resume(key); err != nil || got != key || f.cursor(key) != key {
		t.Fatal("legacy cursor changed")
	}
}
