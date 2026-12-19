package deployables

import (
	"fmt"
	"strings"
	"testing"
)

func TestRuntimeSettingsAreValidatedOnEveryChangedField(t *testing.T) {
	yes := func(string, string) bool { return true }
	private := map[string]any{"clientRef": "do-not-publish"}
	badStores := map[string]any{"v1:deployables:store:one": map[string]any{"api": "one"}}
	many := map[string]any{}
	for i := 0; i < 17; i++ {
		many[fmt.Sprintf("store%02d", i)] = map[string]any{}
	}
	full := map[string]any{}
	for i := 0; i < 64; i++ {
		full[fmt.Sprintf("key%02d", i)] = strings.Repeat("界", 2048)
	}
	for _, tc := range []struct {
		field string
		value any
		ok    bool
	}{
		{"settings", map[string]any{"apiBase": "public"}, true},
		{"settings", private, false},
		{"storeSettings", map[string]any{"store.one": map[string]any{"channel": "fixture"}}, true},
		{"storeSettings", map[string]any{"store": private}, false},
		{"storeSettings", badStores, false}, {"storeSettings", many, false},
		{"storeSettings", map[string]any{"store": nil}, false},
		{"storeSettings", map[string]any{"one": full}, true},
		{"storeSettings", map[string]any{"one": full, "two": map[string]any{"one": "1"}}, false},
	} {
		if err := checkSiteWrite(nil, map[string]any{tc.field: tc.value}, yes); (err == nil) != tc.ok {
			t.Errorf("%s accepted=%v, error=%v", tc.field, err == nil, err)
		}
	}
}

func TestGroupedPublicSettings(t *testing.T) {
	current := map[string]any{"first": "old", "second": "two", "keep": "three"}
	for _, bad := range []string{"", "null", "[]", `[{"field":"first","entry":"safe"},{"field":"first","remove":true}]`, `[{"field":"second","entry":"foo","remove":true}]`, `[{"field":"second"}]`, `[{"field":"missing","remove":true}]`, `[{"field":"xRef","entry":"val"}]`, `[{"field":"x","entry":"foo bar"}]`, `[{"field":"first","scope":"bad","remove":true}]`, `[{"field":"first","remove":true}]{}`, strings.Repeat("x", 5000)} {
		if _, err := applySettingEdits(current, bad); err == nil {
			t.Fatal("invalid patch")
		}
	}
	got, err := applySettingEdits(current, `[{"field":"first","entry":"new"},{"field":"second","remove":true},{"field":"newKey","entry":"dark"}]`)
	if err != nil || len(got) != 3 || got["first"] != "new" || got["newKey"] != "dark" || got["keep"] != "three" || current["first"] != "old" || current["second"] != "two" {
		t.Fatal("invalid merge or changed input", err)
	}
}
