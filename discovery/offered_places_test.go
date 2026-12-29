package discovery

import "testing"

// What a field says where places decide is held to the same rule as what it says elsewhere.
func TestAFieldHasAnotherSentenceByPlace(t *testing.T) {
	for name, kept := range map[string]bool{"label": true, "other": false} {
		for says, fine := range map[string]bool{"What it is called here.": true, "": false, "Two. Of them.": false} {
			b := Binding{Channel: "builtin", Operation: "things", Intent: "list", Offered: &Offered{Read: &OfferedRead{
				Fields: []OfferedField{{Name: "label", Says: "What it is called."}}, ByPlace: map[string]string{name: says}}}}
			if why := unkept(App{ID: "things", Tasks: []Binding{b}}, b); (why == "") != (kept && fine) {
				t.Errorf("%s says %q: %q", name, says, why)
			}
		}
	}
}
