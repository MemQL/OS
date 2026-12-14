package screen_test

import (
	"testing"

	"github.com/MemQL/OS/interface/screen"
)

func TestOptionsSetAndGetByName(t *testing.T) {
	for _, option := range screen.AllOptions {
		for _, value := range option.Values {
			var o screen.Options
			if !o.Set(option.Name, value) {
				t.Fatalf("Set(%q, %q) refused a known option", option.Name, value)
			}
			if got, ok := o.Get(option.Name); !ok || got != value {
				t.Errorf("Get(%q) = %q, %v after setting %q", option.Name, got, ok, value)
			}
			for _, other := range screen.AllOptions {
				if other.Name == option.Name {
					continue
				}
				if got, _ := o.Get(other.Name); got != "" {
					t.Errorf("setting %s changed %s to %q", option.Name, other.Name, got)
				}
			}
		}
	}
}

func TestOptionsRefuseAnUnknownName(t *testing.T) {
	var o screen.Options
	if o.Set("colour", "red") {
		t.Error(`Set("colour") accepted a name that is not an option`)
	}
	if o != (screen.Options{}) {
		t.Errorf("Set of an unknown name changed the options: %+v", o)
	}
	if got, ok := o.Get("colour"); ok || got != "" {
		t.Errorf(`Get("colour") = %q, %v, want "", false`, got, ok)
	}
}
