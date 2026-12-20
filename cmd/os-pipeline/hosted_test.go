package main

import (
	"testing"
)

func TestHostedSelection(t *testing.T) {
	for _, test := range []struct {
		pkg                      string
		version                  int64
		configured, explicit, ok bool
	}{
		{"", 0, false, false, true}, {"", 0, true, false, false}, {"", 0, false, true, false}, {"sample", 0, true, true, false}, {"", 2, true, true, false},
		{"sample", 2, false, true, false}, {"sample", 2, true, true, false}, {"v1:deployables:package:sample", 2, true, true, true},
	} {
		if validSelection(test.pkg, test.version, test.configured, test.explicit) != test.ok {
			t.Error("unexpected selection", test.pkg, test.version)
		}
	}
	if db := openQueue("invalid%"); db != nil {
		db.Close()
		t.Fatal("malformed setting accepted")
	}
}
