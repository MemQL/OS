package look

import (
	"slices"
	"testing"
)

func TestOrderIsByFamilyThenPlace(t *testing.T) {
	looks := []Look{
		{ID: "e", Family: "character", Place: 1},
		{ID: "c", Family: "soft", Place: 2},
		{ID: "a", Family: "plain", Place: 1},
		{ID: "d", Family: "strong", Place: 1},
		{ID: "b", Family: "soft", Place: 1},
		{ID: "f", Family: "plain", Place: 3},
	}
	if err := order(looks); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, l := range looks {
		ids = append(ids, l.ID)
	}
	if want := []string{"a", "f", "b", "c", "d", "e"}; !slices.Equal(ids, want) {
		t.Fatalf("order %v, want %v", ids, want)
	}
}

func TestOrderRefusesTwoLooksInOnePlace(t *testing.T) {
	looks := []Look{
		{ID: "a", Family: "soft", Place: 2},
		{ID: "b", Family: "plain", Place: 1},
		{ID: "c", Family: "soft", Place: 2},
	}
	if err := order(looks); err == nil {
		t.Fatal("order took two looks at soft, place 2")
	}
}
