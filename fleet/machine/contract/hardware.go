package contract

import (
	"regexp"
	"strings"
)

// What a processor or a system is called that has none of the names below.
const (
	AnyPC    = "Intel or AMD processor"
	AnyARM   = "ARM processor"
	AnyLinux = "Linux"
)

// The words that a processor's name is made of, beside its maker and its number.
// The list is closed: a stranger's request can say nothing else to the person who
// reads it before they approve.
var chipWords = []string{
	"Core", "Core2", "Duo", "Quad", "Ultra", "Xeon", "Bronze", "Silver", "Gold", "Platinum", "Pentium", "Celeron", "Atom",
	"Ryzen", "Threadripper", "EPYC", "Athlon", "PRO", "AI", "Max", "Max+", "HX", "X", "Plus", "Elite",
}

var (
	aNumber     = regexp.MustCompile(`\A[A-Za-z]{0,2}[0-9]?-?[0-9]{1,5}[A-Z]{0,2}[0-9]?[A-Z]?\z`) // i9-14900K, 7950X3D, v4
	appleChip   = regexp.MustCompile(`\AApple [MA][1-9][0-9]?( [A-Z][a-z]{1,9})?\z`)
	macSystem   = regexp.MustCompile(`\AmacOS [1-9][0-9]?(\.[0-9]{1,3}){0,2}\z`)
	windowsForm = regexp.MustCompile(`\AWindows (1[01]( 2[0-9]H[12])?|Server 20[1-9][0-9])\z`)
	linuxNumber = regexp.MustCompile(`\A[1-9][0-9]{0,3}(\.[0-9]{1,3}){0,2}\z`)
)

// linuxes are the systems by the name that they have in their own os-release.
var linuxes = map[string]string{
	"almalinux": "AlmaLinux", "amzn": "Amazon Linux", "arch": "Arch Linux", "bazzite": "Bazzite", "cachyos": "CachyOS",
	"centos": "CentOS Stream", "debian": "Debian", "elementary": "elementary OS", "endeavouros": "EndeavourOS", "fedora": "Fedora",
	"kali": "Kali Linux", "linuxmint": "Linux Mint", "manjaro": "Manjaro", "nixos": "NixOS", "ol": "Oracle Linux",
	"opensuse-leap": "openSUSE Leap", "opensuse-tumbleweed": "openSUSE Tumbleweed", "pop": "Pop!_OS", "raspbian": "Raspberry Pi OS",
	"rhel": "Red Hat Enterprise Linux", "rocky": "Rocky Linux", "ubuntu": "Ubuntu", "zorin": "Zorin OS",
}

// chipWord is a word of a processor's name as it is written here, or "".
func chipWord(word string) string {
	for _, known := range chipWords {
		if strings.EqualFold(word, known) {
			return known
		}
	}
	if aNumber.MatchString(word) {
		return word
	}
	return ""
}

// PlainChip is a processor's name without what its maker adds: marks, clock
// speeds, how many cores, and which graphics are beside it. kind is what it is
// called when nothing of the name is known.
func PlainChip(name, kind string) string {
	name = strings.NewReplacer("(R)", " ", "(r)", " ", "(TM)", " ", "(tm)", " ", "®", " ", "™", " ", "CPU", " ").Replace(name)
	if apple := strings.Join(strings.Fields(name), " "); appleChip.MatchString(apple) {
		return apple
	}
	var out []string
	for _, word := range strings.Fields(name) {
		if len(out) == 0 {
			switch word {
			case "Intel", "AMD", "Snapdragon":
				out = append(out, word)
			}
			continue
		}
		known := chipWord(word)
		if known == "" || len(out) == 7 {
			break
		}
		out = append(out, known)
	}
	if len(out) < 2 {
		return kind
	}
	return strings.Join(out, " ")
}

// plainChip is whether a name is one of PlainChip's making.
func plainChip(name string) bool {
	return name == AnyPC || name == AnyARM || name != "" && PlainChip(name, "") == name
}

// PlainLinux is a Linux by its own id and number.
func PlainLinux(id, number string) string {
	name, ok := linuxes[id]
	if !ok {
		return AnyLinux
	}
	if linuxNumber.MatchString(number) {
		name += " " + number
	}
	return name
}

func plainSystem(name string) bool {
	if name == AnyLinux || macSystem.MatchString(name) || windowsForm.MatchString(name) {
		return true
	}
	for _, known := range linuxes {
		if rest, ok := strings.CutPrefix(name, known); ok && (rest == "" || rest[0] == ' ' && linuxNumber.MatchString(rest[1:])) {
			return true
		}
	}
	return false
}
