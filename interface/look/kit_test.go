package look_test

import (
	"testing"

	"github.com/MemQL/OS/interface/look"
)

func TestKitCheckIsBrandingsRule(t *testing.T) {
	if err := look.Neutral().Check(); err != nil {
		t.Fatalf("Neutral: %v", err)
	}
	cases := map[string]func(*look.Kit){
		"light darker than its text":  func(k *look.Kit) { k.Light.Background, k.Light.Text = "#171717", "#FFFFFF" },
		"text #777777 on white, 4.48": func(k *look.Kit) { k.Light.Background, k.Light.Text = "#FFFFFF", "#777777" },
		"onAccent #EEEEEE on #FFFFFF": func(k *look.Kit) { k.Light.Accent, k.Light.OnAccent = "#FFFFFF", "#EEEEEE" },
		`background "#fff"`:           func(k *look.Kit) { k.Light.Background = "#fff" },
		"dark lighter than its text":  func(k *look.Kit) { k.Dark.Background, k.Dark.Text = "#F5F5F5", "#171717" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			k := look.Neutral()
			change(&k)
			if err := k.Check(); err == nil {
				t.Fatal("Check passed")
			}
		})
	}
}
