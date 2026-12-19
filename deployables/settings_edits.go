package deployables

import (
	"encoding/json"
	"github.com/MemQL/Engine/component/memql"
	"io"
	"maps"
	"strings"
)

type settingEdit struct {
	Field  string  `json:"field"`
	Entry  *string `json:"entry,omitempty"`
	Remove bool    `json:"remove,omitempty"`
}

// This is one placement and one row-version fence, even for a group of
// changes. Validate every operation before sending a single mutation.
func applySettingEdits(current map[string]any, raw string) (map[string]any, error) {
	if len(raw) > 4096 {
		return nil, memql.ErrInvalidArgument
	}
	var edits []settingEdit
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&edits) != nil || d.Decode(new(any)) != io.EOF || len(edits) < 1 || len(edits) > 8 {
		return nil, memql.ErrInvalidArgument
	}
	next := maps.Clone(current)
	if next == nil {
		next = map[string]any{}
	}
	seen := map[string]bool{}
	for _, edit := range edits {
		key := edit.Field
		if !publicSetting.MatchString(key) || strings.HasSuffix(key, "Ref") || seen[key] {
			return nil, memql.ErrInvalidArgument
		}
		seen[key] = true
		if edit.Remove {
			if _, ok := current[key]; !ok || edit.Entry != nil {
				return nil, memql.ErrInvalidArgument
			}
			delete(next, key)
		} else {
			if edit.Entry == nil || !publicValue.MatchString(*edit.Entry) {
				return nil, memql.ErrInvalidArgument
			}
			next[key] = *edit.Entry
		}
	}
	if checkSettings("settings", next) != nil {
		return nil, memql.ErrInvalidArgument
	}
	return next, nil
}
