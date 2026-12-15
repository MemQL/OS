package branding

import (
	"strings"
	"testing"

	builtin "github.com/MemQL/OS/branding/kits"
)

func modeMap(m builtin.Mode) map[string]any {
	return map[string]any{"background": m.Background, "text": m.Text, "accent": m.Accent, "onAccent": m.OnAccent}
}

func TestBuiltinKitsPassThePaletteRule(t *testing.T) {
	for _, k := range builtin.Builtin() {
		if err := validateModes(modeMap(k.Light), modeMap(k.Dark)); err != nil {
			t.Errorf("%s: %v", k.ID, err)
		}
	}
}

func TestBuiltinMarksPassTheSVGRules(t *testing.T) {
	for _, k := range builtin.Builtin() {
		for name, mark := range map[string][]byte{"light": k.MarkLight, "dark": k.MarkDark} {
			if _, _, err := inspectSVG(mark); err != nil {
				t.Errorf("%s %s: %v", k.ID, name, err)
			}
			if strings.Contains(string(mark), "<script") {
				t.Errorf("%s %s: script", k.ID, name)
			}
		}
	}
}
