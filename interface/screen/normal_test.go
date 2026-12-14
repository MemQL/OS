package screen_test

import (
	"testing"

	"github.com/MemQL/OS/interface/screen"
)

func TestNormalize(t *testing.T) {
	s := addPasskey(t)
	for _, tc := range refusals(t) {
		if tc.rule != 4 {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			base := tc.base(t)
			changed := with(base, tc.edit)
			if changed.ID() == base.ID() {
				t.Fatal("the case changes nothing")
			}
			once := screen.Normalize(changed, s)
			if once.ID() != base.ID() {
				t.Fatalf("Normalize gave %+v, want its base %+v", once.Options, base.Options)
			}
			if twice := screen.Normalize(once, s); twice.ID() != once.ID() {
				t.Fatal("a second Normalize changed it")
			}
		})
	}
}

func TestNormalizeFillsTheFrameRegions(t *testing.T) {
	s := addPasskey(t)
	c := with(baseC(t), func(a *screen.Arrangement) {
		a.Regions["main"] = append([]screen.Role{"brand"}, a.Regions["main"]...)
		delete(a.Regions, "backdrop")
	})
	n := screen.Normalize(c, s)
	if roles, ok := n.Regions["backdrop"]; !ok || roles == nil || len(roles) != 0 {
		t.Fatalf("backdrop = %#v, want an empty list", roles)
	}
	if _, ok := c.Regions["backdrop"]; ok {
		t.Fatal("Normalize changed its argument's regions")
	}
	if err := screen.Check(n, s); err != nil {
		t.Fatalf("the normal form is refused: %v", err)
	}
	if err := screen.Check(c, s); err == nil {
		t.Fatal("a missing backdrop passed as normal form")
	}
}
