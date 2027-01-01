// Package host knows the machine that the worker runs on: what is built into it,
// how a program starts there at login, and where it keeps a key. Nothing here
// runs at import.
package host

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// Info is what a machine is, and how it stands right now. It holds no
// identifier of the machine, no name of a file and nothing about its person.
type Info struct {
	Kind    string // contract.Mac, Windows or Linux
	Chip    string
	ARM     bool // the processor speaks ARM
	System  string
	Build   int // of Windows
	Server  bool
	Systemd bool // Linux: its services run, the person's own too
	// Distribution is which Linux it is, as it calls itself: ubuntu, fedora. It
	// decides where Docker comes from, and is told to nobody.
	Distribution string
	CardClosed   bool // Linux: this person may not use the graphics card that would run the models
	NoLimits     bool // Linux: it cannot keep a container to its share of the memory
	NoVirtual    bool // virtualization is known to be switched off
	Cards        []Card
	MemoryGB     int
	FreeBytes    uint64
	DiskBytes    uint64
	OnBattery    bool
}

// Card is a graphics card of its own. A Mac's graphics use the Mac's memory, and
// are none.
type Card struct {
	Maker    string // NVIDIA or AMD
	Name     string
	MemoryGB int
	Driver   string // as its maker counts them, "" when it is missing
}

const (
	NVIDIA = "NVIDIA"
	AMD    = "AMD"
)

// Spare is the memory that stays free beside a model.
const Spare = 2 << 30

var silicon = regexp.MustCompile(`^Apple [MA][1-9][0-9]*( [A-Za-z0-9]+)*$`)
var systemVersion = regexp.MustCompile(`^macOS ([1-9][0-9]*)(\.[0-9]+){0,2}$`)
var errUnsupported = errors.New("this system cannot be read by this program")

// Inspect reads this machine.
func Inspect() (Info, error) { return inspectPlatform() }

// diskSpace is what is free where the person's own Ollama keeps its models.
func diskSpace() (uint64, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, errors.New("home directory unavailable")
	}
	return Room(ModelFolder(home))
}

// ModelFolder is where an Ollama that the person starts keeps its models.
func ModelFolder(home string) string {
	if chosen := os.Getenv("OLLAMA_MODELS"); filepath.IsAbs(chosen) {
		return chosen
	}
	return filepath.Join(home, ".ollama", "models")
}

// MacOS is the first number of a Mac's system, or 0.
func (i Info) MacOS() int {
	parts := systemVersion.FindStringSubmatch(i.System)
	if parts == nil {
		return 0
	}
	major, _ := strconv.Atoi(parts[1])
	return major
}

// kind is the machine's system. Macs were the only machines once, and whoever
// says nothing of it means one.
func (i Info) kind() string {
	if i.Kind == "" {
		return contract.Mac
	}
	return i.Kind
}

// Supported is whether the machine can run models for a fleet.
func Supported(i Info) bool { return i.NoModels() == "" }

// NoModels is why this machine cannot run models, or "". It goes by what is built
// into the machine, and not by what is installed or busy right now.
func (i Info) NoModels() string {
	if i.kind() == contract.Mac {
		switch {
		case i.MacOS() < 13:
			return contract.WhySystem
		case !silicon.MatchString(i.Chip):
			return contract.WhyChip
		case i.MemoryGB < 16:
			return contract.WhyMemory
		}
		return ""
	}
	switch {
	case i.kind() == contract.Linux && !i.Systemd:
		return contract.WhySystemd
	case i.kind() == contract.Windows && i.ARM:
		return contract.WhyChip
	case i.kind() == contract.Windows && i.Build < 19045:
		return contract.WhySystem
	}
	// On a processor alone an answer takes minutes, which is no use to anybody.
	card, ok := i.Card()
	// The one that works may be a small one inside the processor, beside the one that
	// the person means.
	mute := slices.ContainsFunc(i.Cards, func(c Card) bool { return c.Driver == "" })
	switch {
	case !ok:
		return contract.WhyCard
	case mute && (card.Driver == "" || card.MemoryGB < 8):
		return contract.WhyDriver
	case card.MemoryGB < 8:
		return contract.WhyCardMemory
	case card.Maker == NVIDIA && !newEnough(card.Driver, i.oldestDriver()):
		return contract.WhyDriver
	case i.MemoryGB < 8:
		return contract.WhyMemory
	}
	return ""
}

// NoWorkbench is why this machine cannot be a workbench, or "". A workbench is a
// sealed Linux container, which takes a virtual machine on a Mac and on Windows.
func (i Info) NoWorkbench() string {
	switch i.kind() {
	case contract.Linux:
		switch {
		case !i.Systemd:
			return contract.WhySystemd
		case i.MemoryGB < 4:
			return contract.WhyMemory
		case i.NoLimits:
			return contract.WhyLimits
		}
		return ""
	case contract.Windows:
		if i.Server || i.Build < 19045 || i.Build >= 22000 && i.Build < 22631 {
			return contract.WhySystem
		}
	}
	switch {
	case i.MemoryGB < 8:
		return contract.WhyMemory
	case i.NoVirtual:
		return contract.WhyVirtual
	}
	return ""
}

// TakesOllama and TakesDocker are whether a new one can be installed here. What is
// installed already works on a Mac with an older system too.
func (i Info) TakesOllama() bool { return i.kind() != contract.Mac || i.MacOS() >= 14 }
func (i Info) TakesDocker() bool { return i.kind() != contract.Mac || i.MacOS() >= 15 }

// Card is the graphics card with the most memory. One whose driver works comes
// before one whose driver is missing.
func (i Info) Card() (Card, bool) {
	var best Card
	found := false
	for _, card := range i.Cards {
		if !found || (card.Driver != "") != (best.Driver != "") && card.Driver != "" || (card.Driver != "") == (best.Driver != "") && card.MemoryGB > best.MemoryGB {
			best, found = card, true
		}
	}
	return best, found
}

// oldestDriver is what Ollama asks of NVIDIA's driver.
func (i Info) oldestDriver() string {
	if i.kind() == contract.Windows {
		return "551.61"
	}
	return "550"
}

// newEnough compares numbers such as 551.61 and 550.54.14, part by part.
func newEnough(have, need string) bool {
	h, n := strings.Split(have, "."), strings.Split(need, ".")
	for at, part := range n {
		if at >= len(h) {
			return false
		}
		a, err := strconv.Atoi(h[at])
		b, _ := strconv.Atoi(part)
		if err != nil || a != b {
			return err == nil && a > b
		}
	}
	return true
}

// Fits is whether a model of this size fits into the memory that is free right
// now, and Could whether it would with every other program closed. On a graphics
// card nobody can tell what is free, so there both go by its size.
func (i Info) Fits(bytes uint64) bool {
	if i.kind() == contract.Mac {
		return i.FreeBytes >= bytes+Spare
	}
	return i.Could(bytes)
}
func (i Info) Could(bytes uint64) bool {
	if i.kind() == contract.Mac {
		return bytes+Spare <= uint64(i.MemoryGB)<<30
	}
	card, _ := i.Card()
	return bytes+Spare/2 <= uint64(card.MemoryGB)<<30
}

// gigabytes is the memory that a machine was sold with. Its system keeps a little
// back, and counts the rest.
func gigabytes(total uint64) int {
	for _, size := range []uint64{2, 4, 6, 8, 12, 16, 24, 32, 48, 64, 96, 128, 192, 256, 384, 512, 768, 1024, 1536, 2048} {
		if whole := size << 30; total <= whole && total >= whole/100*93 {
			return int(size)
		}
	}
	return int((total + 1<<29) >> 30)
}
