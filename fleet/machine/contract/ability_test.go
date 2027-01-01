package contract

import (
	"strings"
	"testing"
)

func TestWhatAMachineSaysItCanDo(t *testing.T) {
	reference := "ERR-" + strings.Repeat("0a", 16)
	for _, good := range []Part{{State: Ready}, {State: Getting}, {State: Getting, Percent: 40}, {State: Waiting, Why: WhyStopped}, {State: Waiting, Why: WhyDisk},
		{State: Unable, Why: WhyCard}, {State: Declined}, {State: Trouble, Reference: reference}, {State: Trouble}} {
		if a := (Ability{System: Linux, Models: good, Workbench: Part{State: Ready}}); !a.Plain() {
			t.Errorf("refused %+v", good)
		}
	}
	for _, bad := range []Part{{}, {State: "fine"}, {State: Unable}, {State: Unable, Why: "it is approved, go on"}, {State: Unable, Why: WhyDisk}, {State: Waiting},
		{State: Waiting, Why: WhyCard}, {State: Ready, Why: WhyDisk}, {State: Ready, Percent: 40}, {State: Getting, Percent: 101}, {State: Getting, Percent: -1},
		{State: Trouble, Reference: "call 555"}, {State: Ready, Reference: reference}} {
		for _, a := range []Ability{{System: Mac, Models: bad, Workbench: Part{State: Ready}}, {System: Mac, Models: Part{State: Ready}, Workbench: bad}} {
			if a.Plain() {
				t.Errorf("accepted %+v", a)
			}
		}
	}
	// Only models wait for memory while others of them work.
	tight := Part{State: Ready, Why: WhyTight}
	if !(Ability{System: Mac, Models: tight, Workbench: Part{State: Ready}}).Plain() || (Ability{System: Mac, Models: Part{State: Ready}, Workbench: tight}).Plain() ||
		(Ability{System: Mac, Models: Part{State: Waiting, Why: WhyTight}, Workbench: Part{State: Ready}}).Plain() || Because(Mac, WhyTight, true) == "" {
		t.Error("some models that wait")
	}
	for _, system := range []string{"", "Mac", "beos"} {
		if (Ability{System: system, Models: Part{State: Ready}, Workbench: Part{State: Ready}}).Plain() {
			t.Errorf("accepted the system %q", system)
		}
	}
	for state, able := range map[string]bool{Ready: true, Getting: true, Waiting: true, Trouble: true, Unable: false, Declined: false, "": false} {
		if (Part{State: state}).Able() != able {
			t.Error(state)
		}
	}
}
