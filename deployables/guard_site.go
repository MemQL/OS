package deployables

// guard_site.go -- the rules of a site that a mutation body cannot state.

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/memql"
)

const (
	maxSettings     = 64
	maxSettingValue = 2048
	previewPart     = "app:deployables/preview"
)

// A settings key is one a bundle can read as an identifier.
var settingKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

// guardSite runs on every write to a site, a direct one as well as a named
// mutation: the engine calls it with the row as it will be stored.
func guardSite(_ context.Context, w *memql.GuardedWrite) error {
	return checkSiteWrite(w.Prior, w.Row(), func(account string) bool {
		return w.OrganizationCapable(account, "execute", previewPart)
	})
}

// checkSiteWrite refuses a change of a site's sandbox settings that breaks a
// rule on a setting, or whose writer does not hold the preview part in the
// account the site is in. A write that leaves the settings alone passes.
func checkSiteWrite(prior, row map[string]any, holdsPreview func(account string) bool) error {
	if reflect.DeepEqual(prior["sandboxSettings"], row["sandboxSettings"]) {
		return nil
	}
	if err := checkSettings(row["sandboxSettings"]); err != nil {
		return err
	}
	account, _ := row["accountId"].(string)
	if !holdsPreview(account) {
		return fmt.Errorf("%w: a change of sandboxSettings requires execute on %s in account %q",
			memql.ErrCapabilityNotHeld, previewPart, account)
	}
	return nil
}

func checkSettings(v any) error {
	if v == nil {
		return nil
	}
	settings, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("sandboxSettings is %T, not an object", v)
	}
	if len(settings) > maxSettings {
		return fmt.Errorf("sandboxSettings holds %d keys, more than %d", len(settings), maxSettings)
	}
	for key, value := range settings {
		if !settingKey.MatchString(key) || strings.HasSuffix(key, "Ref") {
			return fmt.Errorf("invalid settings key %q", key)
		}
		if s, ok := value.(string); !ok || utf8.RuneCountInString(s) > maxSettingValue {
			return fmt.Errorf("settings key %q: its value is not a plain string of at most %d characters", key, maxSettingValue)
		}
	}
	return nil
}
