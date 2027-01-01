package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// windowsReadings is what Windows answers when it is asked for its numbers.
type windowsReadings struct {
	arm       bool
	chip      string
	build     int
	release   string // such as 24H2
	product   string // such as Windows Server 2025 Standard
	server    bool
	total     uint64
	free      uint64
	disk      uint64
	battery   bool
	virtual   bool // the processor offers it, or something uses it already
	adapters  []adapter
	nvidiaSMI func(ctx context.Context, name string, args ...string) (string, error)
}

// WindowsModules has Windows' own PowerShell go by its own modules. Where the person has
// started this program from another one, that one's stand in front, and do not work here.
func WindowsModules() string {
	return "PSModulePath=" + os.Getenv("SystemRoot") + `\System32\WindowsPowerShell\v1.0\Modules`
}

// adapter is a graphics card as its driver has written it down. That stays when
// somebody takes the card out.
type adapter struct {
	name, maker, driver string
	memory              uint64
	gone                bool
}

func (w windowsReadings) info(ctx context.Context) (Info, error) {
	if w.total == 0 || w.build == 0 {
		return Info{}, errors.New("Windows does not say what it is")
	}
	kind := contract.AnyPC
	if w.arm {
		kind = contract.AnyARM
	}
	memory := gigabytes(w.total)
	cards := nvidiaCards(ctx, w.nvidiaSMI, memory)
	listed := len(cards) > 0
	for _, a := range w.adapters {
		switch {
		case a.gone:
		case strings.HasPrefix(a.maker, "Advanced Micro Devices"), strings.HasPrefix(a.maker, "AMD"):
			cards = append(cards, Card{Maker: AMD, Name: a.name, MemoryGB: gigabytes(a.memory), Driver: a.driver})
		case strings.HasPrefix(a.maker, "NVIDIA") && !listed:
			// Its driver is from before NVIDIA's tool came with it, so it counts as none.
			cards = append(cards, Card{Maker: NVIDIA, Name: a.name})
		}
	}
	return Info{
		Kind: contract.Windows, ARM: w.arm, Chip: contract.PlainChip(w.chip, kind), System: w.system(), Build: w.build, Server: w.server,
		// On ARM Windows does not say it, and every such computer has it.
		NoVirtual: !w.virtual && !w.arm, Cards: cards, MemoryGB: memory, FreeBytes: w.free, DiskBytes: w.disk, OnBattery: w.battery,
	}, nil
}

// system is what a person calls it. The registry of a Windows 11 still says that
// it is a Windows 10, so its build number decides.
func (w windowsReadings) system() string {
	if w.server {
		for word := range strings.FieldsSeq(w.product) {
			if len(word) == 4 && strings.HasPrefix(word, "20") {
				return "Windows Server " + word
			}
		}
	}
	name := "Windows 10"
	if w.build >= 22000 {
		name = "Windows 11"
	}
	if full := fmt.Sprintf("%s %s", name, w.release); (contract.Facts{Name: "PC", Chip: contract.AnyPC, Memory: 1, System: full, Version: "1"}).Plain() {
		return full
	}
	return name
}
