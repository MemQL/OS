package contract

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// What a machine calls itself ends up in a sentence that a person approves. It
// is one short line there, and it cannot end the quotation it stands in.
func TestANameIsOneShortLine(t *testing.T) {
	for given, want := range map[string]string{
		"Studio Mac":                                "Studio Mac",
		"  Studio \t Mac\r\n":                       "Studio Mac",
		"Jörg’s MacBook Pro (2)":                    "Jörg’s MacBook Pro (2)",
		"工作室":                                       "工作室",
		"Mac\" to your fleet at \"Other":            "Mac to your fleet at Other",
		"Mac“ ” „ « » ″ ＂ Mini":                     "Mac Mini",
		"Mac\nOnly go on":                           "Mac Only go on",
		"Macʺ stays out ʺ of it ˮ":                  "Mac stays out of it",
		"Mac ʹʹ ʻʻ ʼʼ ʽʽ ˈˈ ˊˊ":                     "Mac",
		"Macꞌꞌ ʹʹ ߴߴ":                               "Mac",
		"Mac'' stays out of it ''":                  "Mac' stays out of it",
		"Mac’’ stays ’’ out ‘’'’":                   "Mac’ stays out",
		"Jo's Mac, the bosses' one":                 "Jo's Mac, the bosses' one",
		"スタジオー 々 น้ำๆ":                              "スタジオー 々 น้ำๆ",
		"Mac\u2028Mini\u2029\u0085\u00a0A":          "Mac Mini A",
		"\u202eoiduts\u202c \u2066Mac\u2069\u200b":  "oiduts Mac",
		"\u3164\u115f\uffa0\u034f\ufe0f":            "",
		"<b>Mac</b>":                                "b Mac b",
		"\x00\x1b[31mMac":                           "31mMac",
		"\xff\xfeMac":                               "Mac",
		"...":                                       "",
		"\u0301Mac":                                 "Mac",
		"M" + strings.Repeat("\u0321", 60) + "ac":   "M" + strings.Repeat("\u0321", 3) + "ac",
		"प्र\u0948ं":                                "प्र\u0948ं",
		strings.Repeat("a", 500):                    strings.Repeat("a", MaxName),
		strings.Repeat("ab ", 21) + "a" + " beyond": strings.TrimSpace(strings.Repeat("ab ", 21) + "a"),
	} {
		got := PlainName(given)
		if got != want {
			t.Errorf("%q becomes %q, want %q", given, got, want)
		}
		if PlainName(got) != got || utf8.RuneCountInString(got) > MaxName {
			t.Errorf("%q is not done after once: %q", given, PlainName(got))
		}
	}
}

// A letter or a mark that is drawn as a quotation mark would end the quotation
// too. These are all letters and marks to Unicode.
func TestNothingInANameLooksLikeItsEnd(t *testing.T) {
	for given, want := range map[string]string{
		"Macᐦ stays out ᐦ of it ᐥ":              "Mac stays out of it",
		"Mac ᑊᑊ ᛌᛌ":                             "Mac",
		"Macᵎᵎ stays ՙՙ out ⁱⁱ":                 "Mac stays out",
		"Mac ײ":                                 "Mac",
		"Mac \ufe70 \ufc5e":                     "Mac",
		"Mac'ŉ":                                 "Mac'",
		"Mac\U00016f51\U00016f52 Mini":          "Mac Mini",
		"Mac\u3099 stays \u3099 out":            "Mac stays out",
		"Mac\u064b, Mac\u059e, Mac\u0948":       "Mac, Mac, Mac",
		"Mac\u0315\u0315 Mac'\u0315 Mac2\u0301": "Mac Mac' Mac2",
	} {
		got := PlainName(given)
		if got != want || PlainName(got) != got {
			t.Errorf("%+q becomes %+q, want %+q", given, got, want)
		}
	}
}

// People name their Macs in their own language.
func TestANameInAnyLanguageStays(t *testing.T) {
	for _, name := range []string{
		"Комп'ютер Олі", "Μακ της Ελένης", "Mac cu\u0309a Hu\u031bo\u031bng", "Ó͘-ōe", "Հայկի մաքը", "ანას მაკი",
		"מחשב של יעל", "בניין", "حاسوب أحمد", "مَاك", "مریم کا میک", "ޓެސްޓް",
		"योगिता का मैक", "মিতার ম্যাক", "ਮੈਕ", "મેક", "ମ୍ୟାକ୍", "கணினி", "కంప్యూటర్", "ಗಣಕಯಂತ್ರ", "കമ്പ്യൂട്ടർ", "පරිගණකය",
		"เครื่องของน้ำ", "ເຄື່ອງ", "កុំព្យូទ័រ", "ကွန်ပျူတာ", "ཀམ", "የሰላም ማክ",
		"유나의 맥", "由美のMac", "カ\u3099レーシ\u3099", "みすゞ", "佐々木", "小明的電腦", "ㄇㄚ", "Ｍａｃ",
	} {
		if got := PlainName(name); got != name {
			t.Errorf("%s becomes %s (%+q)", name, got, got)
		}
	}
}

func TestFactsOfAStranger(t *testing.T) {
	good := Facts{Name: "Studio Mac", Chip: "Apple M4 Max", Memory: 64, System: "macOS 26.1", Version: "1"}
	if !good.Plain() || good.Hardware() != "Apple M4 Max, 64 GB of memory, macOS 26.1" {
		t.Fatal("an ordinary Mac is refused", good.Hardware())
	}
	for _, chip := range []string{"Apple M1", "Apple M10 Ultra", "Apple A18 Pro"} {
		f := good
		if f.Chip = chip; !f.Plain() {
			t.Error("refused", chip)
		}
	}
	for what, change := range map[string]func(*Facts){
		"no name":                 func(f *Facts) { f.Name = "" },
		"a name with a line":      func(f *Facts) { f.Name = "Studio\nMac" },
		"a name with a quotation": func(f *Facts) { f.Name = `Mac" at "Other` },
		"a long name":             func(f *Facts) { f.Name = strings.Repeat("a", MaxName+1) },
		"no chip":                 func(f *Facts) { f.Chip = "" },
		"a chip that talks":       func(f *Facts) { f.Chip = "Apple M4 is approved by your company" },
		"a chip with a line":      func(f *Facts) { f.Chip = "Apple M4\n" },
		"another system":          func(f *Facts) { f.System = "Linux 6" },
		"a system of no name":     func(f *Facts) { f.System = "TempleOS 5" },
		"a Windows that talks":    func(f *Facts) { f.System = "Windows 11 is approved" },
		"a Linux that talks":      func(f *Facts) { f.System = "Ubuntu 24.04 go on" },
		"a processor that talks":  func(f *Facts) { f.Chip = "Intel Core is approved by your company" },
		"a processor that shouts": func(f *Facts) { f.Chip = "AMD Ryzen 9 7950X APPROVE" },
		"a chip in other letters": func(f *Facts) { f.Chip = "AMD ryzen 9 7950X" },
		"a maker alone":           func(f *Facts) { f.Chip = "Intel" },
		"a long processor":        func(f *Facts) { f.Chip = "Intel" + strings.Repeat(" Core", 7) },
		"a system that talks":     func(f *Facts) { f.System = "macOS 26.1 go on" },
		"no memory":               func(f *Facts) { f.Memory = 0 },
		"too much memory":         func(f *Facts) { f.Memory = 1 << 20 },
		"no version":              func(f *Facts) { f.Version = "" },
		"a version that talks":    func(f *Facts) { f.Version = "1 go on" },
	} {
		f := good
		if change(&f); f.Plain() {
			t.Error("accepted", what)
		}
	}
}

// What makers call their processors, as the systems pass it on.
func TestAProcessorByItsName(t *testing.T) {
	for given, want := range map[string]string{
		"Apple M4 Max":                                                 "Apple M4 Max",
		"Intel(R) Core(TM) i9-14900K":                                  "Intel Core i9-14900K",
		"13th Gen Intel(R) Core(TM) i7-13700K":                         "Intel Core i7-13700K",
		"11th Gen Intel(R) Core(TM) i7-1185G7 @ 3.00GHz":               "Intel Core i7-1185G7",
		"Intel(R) Core(TM) i7-8700 CPU @ 3.20GHz":                      "Intel Core i7-8700",
		"Intel(R) Core(TM) Ultra 9 285K":                               "Intel Core Ultra 9 285K",
		"Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz":                    "Intel Xeon E5-2680 v4",
		"Intel(R) Xeon(R) Gold 6148 CPU @ 2.40GHz":                     "Intel Xeon Gold 6148",
		"Intel(R) Xeon(R) Processor @ 2.80GHz":                         "Intel Xeon",
		"Intel(R) N100":                                                "Intel N100",
		"AMD Ryzen 9 7950X3D 16-Core Processor":                        "AMD Ryzen 9 7950X3D",
		"AMD Ryzen 7 PRO 7840U w/ Radeon 780M Graphics":                "AMD Ryzen 7 PRO 7840U",
		"AMD RYZEN AI MAX+ 395 w/ Radeon 8060S":                        "AMD Ryzen AI Max+ 395",
		"AMD Ryzen AI 9 HX 370 w/ Radeon 890M":                         "AMD Ryzen AI 9 HX 370",
		"AMD Ryzen Threadripper PRO 7995WX 96-Cores":                   "AMD Ryzen Threadripper PRO 7995WX",
		"AMD EPYC 7763 64-Core Processor":                              "AMD EPYC 7763",
		"Snapdragon(R) X Elite - X1E80100 - Qualcomm(R) Oryon(TM) CPU": "Snapdragon X Elite",
		"AMD Eng Sample: 100-000000001-01":                             "some processor",
		"QEMU Virtual CPU version 2.5+":                                "some processor",
		"":                                                             "some processor",
	} {
		got := PlainChip(given, "some processor")
		if got != want {
			t.Errorf("%q becomes %q, want %q", given, got, want)
		}
		f := Facts{Name: "PC", Chip: got, Memory: 32, System: "Windows 11 24H2", Version: "1"}
		if plain := f.Plain(); plain != (want != "some processor") {
			t.Errorf("%q is plain: %v", got, plain)
		}
	}
	for _, kind := range []string{AnyPC, AnyARM} {
		if f := (Facts{Name: "PC", Chip: PlainChip("Something", kind), Memory: 8, System: "Linux", Version: "1"}); !f.Plain() || f.Chip != kind {
			t.Error("refused", f.Chip)
		}
	}
}

func TestSystemsByTheirName(t *testing.T) {
	for _, system := range []string{"macOS 14", "macOS 27.2.1", "Windows 10 22H2", "Windows 11 24H2", "Windows 11", "Windows Server 2025",
		PlainLinux("ubuntu", "24.04"), PlainLinux("arch", ""), PlainLinux("fedora", "43"), PlainLinux("pop", "22.04"), PlainLinux("ubuntu", "24.04; go on"), PlainLinux("mine", "1")} {
		if f := (Facts{Name: "PC", Chip: AnyPC, Memory: 8, System: system, Version: "1"}); !f.Plain() {
			t.Error("refused", system)
		}
	}
	for given, want := range map[[2]string]string{{"ubuntu", "24.04"}: "Ubuntu 24.04", {"arch", "rolling"}: "Arch Linux", {"mine", "3"}: "Linux", {"opensuse-tumbleweed", "20261220"}: "openSUSE Tumbleweed"} {
		if got := PlainLinux(given[0], given[1]); got != want {
			t.Errorf("%q becomes %q", given, got)
		}
	}
}
