package host

import (
	"testing"

	"github.com/MemQL/OS/fleet/machine/contract"
)

func aPC(change func(*Info)) Info {
	i := Info{Kind: contract.Windows, Chip: "AMD Ryzen 9 7950X", System: "Windows 11 24H2", Build: 26100, MemoryGB: 64, FreeBytes: 40 << 30,
		Cards: []Card{{Maker: NVIDIA, Name: "NVIDIA GeForce RTX 4090", MemoryGB: 24, Driver: "566.36"}}}
	if change != nil {
		change(&i)
	}
	return i
}
func aLinux(change func(*Info)) Info {
	i := aPC(nil)
	i.Kind, i.System, i.Build, i.Systemd = contract.Linux, "Ubuntu 24.04", 0, true
	i.Cards[0].Driver = "550.54.14"
	if change != nil {
		change(&i)
	}
	return i
}

// What a machine can do goes by what is built into it. One that can run no models
// can still be a workbench, and the other way round.
func TestWhatAMachineCanDo(t *testing.T) {
	mac := func(chip, system string, memory int) Info {
		return Info{Kind: contract.Mac, Chip: chip, ARM: true, System: system, MemoryGB: memory}
	}
	card := func(c Card) func(*Info) { return func(i *Info) { i.Cards = []Card{c} } }
	for what, c := range map[string]struct {
		info              Info
		models, workbench string
	}{
		"a large Mac":                   {mac("Apple M4 Max", "macOS 27.2.1", 64), "", ""},
		"the smallest Mac for models":   {mac("Apple M1", "macOS 14", 16), "", ""},
		"a Mac with 8 GB":               {mac("Apple M1", "macOS 26.1", 8), contract.WhyMemory, ""},
		"an Intel Mac":                  {mac("Intel Core i9-9880H", "macOS 15.7", 32), contract.WhyChip, ""},
		"an old macOS":                  {mac("Apple M1", "macOS 12.7", 16), contract.WhySystem, ""},
		"an old small Intel Mac":        {mac("Intel Core i5-7360U", "macOS 15", 4), contract.WhyChip, contract.WhyMemory},
		"a Windows PC with a card":      {aPC(nil), "", ""},
		"Windows without a card":        {aPC(func(i *Info) { i.Cards = nil }), contract.WhyCard, ""},
		"a small card":                  {aPC(card(Card{Maker: NVIDIA, MemoryGB: 6, Driver: "566.36"})), contract.WhyCardMemory, ""},
		"an old driver":                 {aPC(card(Card{Maker: NVIDIA, MemoryGB: 24, Driver: "551.23"})), contract.WhyDriver, ""},
		"the oldest driver":             {aPC(card(Card{Maker: NVIDIA, MemoryGB: 24, Driver: "551.61"})), "", ""},
		"a card without a driver":       {aPC(card(Card{Maker: NVIDIA})), contract.WhyDriver, ""},
		"an AMD card":                   {aPC(card(Card{Maker: AMD, MemoryGB: 16, Driver: "32.0.12033.1030"})), "", ""},
		"Windows with 4 GB":             {aPC(func(i *Info) { i.MemoryGB = 4 }), contract.WhyMemory, contract.WhyMemory},
		"virtualization switched off":   {aPC(func(i *Info) { i.NoVirtual = true }), "", contract.WhyVirtual},
		"Windows 10 22H2":               {aPC(func(i *Info) { i.Build = 19045 }), "", ""},
		"Windows 10 21H2":               {aPC(func(i *Info) { i.Build = 19044 }), contract.WhySystem, contract.WhySystem},
		"Windows 11 22H2":               {aPC(func(i *Info) { i.Build = 22621 }), "", contract.WhySystem},
		"a Windows server":              {aPC(func(i *Info) { i.Server = true }), "", contract.WhySystem},
		"Windows on ARM":                {aPC(func(i *Info) { i.ARM = true; i.Cards = nil }), contract.WhyChip, ""},
		"a Linux PC with a card":        {aLinux(nil), "", ""},
		"a Linux server without a card": {aLinux(func(i *Info) { i.Cards = nil }), contract.WhyCard, ""},
		"a Linux with an old driver":    {aLinux(card(Card{Maker: NVIDIA, MemoryGB: 24, Driver: "535.183.01"})), contract.WhyDriver, ""},
		"a small Linux":                 {aLinux(func(i *Info) { i.Cards = nil; i.MemoryGB = 4 }), contract.WhyCard, ""},
		"a tiny Linux":                  {aLinux(func(i *Info) { i.Cards = nil; i.MemoryGB = 2 }), contract.WhyCard, contract.WhyMemory},
		"a Linux without systemd":       {aLinux(func(i *Info) { i.Systemd = false }), contract.WhySystemd, contract.WhySystemd},
		"a Linux without limits":        {aLinux(func(i *Info) { i.NoLimits = true }), "", contract.WhyLimits},
		"two cards, one of them of use": {aLinux(func(i *Info) { i.Cards = append([]Card{{Maker: AMD, MemoryGB: 2, Driver: "amdgpu"}}, i.Cards...) }), "", ""},
		"built-in graphics, and a card without a driver": {aPC(func(i *Info) {
			i.Cards = []Card{{Maker: AMD, MemoryGB: 1, Driver: "32.0.12033.1030"}, {Maker: NVIDIA}}
		}), contract.WhyDriver, ""},
		"built-in graphics alone":        {aPC(card(Card{Maker: AMD, MemoryGB: 1, Driver: "32.0.12033.1030"})), contract.WhyCardMemory, ""},
		"a large card without a driver":  {aLinux(func(i *Info) { i.Cards = append(i.Cards, Card{Maker: NVIDIA, MemoryGB: 48}) }), "", ""},
		"an ARM Linux with NVIDIA's own": {aLinux(func(i *Info) { i.ARM = true; i.Cards[0].MemoryGB = 96 }), "", ""},
	} {
		if got := c.info.NoModels(); got != c.models {
			t.Errorf("%s: models %q, want %q", what, got, c.models)
		}
		if got := c.info.NoWorkbench(); got != c.workbench {
			t.Errorf("%s: workbench %q, want %q", what, got, c.workbench)
		}
		if Supported(c.info) != (c.models == "") {
			t.Error(what, "is supported or not")
		}
		// What it says about itself is something that MemQL takes from a machine.
		for _, why := range []string{c.models, c.workbench} {
			if part := (contract.Part{State: contract.Unable, Why: why}); why != "" && !(contract.Ability{System: c.info.Kind, Models: part, Workbench: part}).Plain() {
				t.Errorf("%s: %q is no reason of the contract", what, why)
			}
		}
	}
}

// What is there works on with an older system, which takes no new one.
func TestWhatCanStillBeInstalled(t *testing.T) {
	mac := func(system string) Info { return Info{Kind: contract.Mac, System: system} }
	for _, c := range []struct {
		info           Info
		ollama, docker bool
	}{{mac("macOS 13.7.2"), false, false}, {mac("macOS 14.0"), true, false}, {mac("macOS 15.1"), true, true}, {aPC(nil), true, true}, {aLinux(nil), true, true}} {
		if c.info.TakesOllama() != c.ollama || c.info.TakesDocker() != c.docker {
			t.Errorf("%s: a new Ollama %v, a new Docker %v", c.info.System, c.info.TakesOllama(), c.info.TakesDocker())
		}
	}
}

func TestWhichModelsFit(t *testing.T) {
	mac := Info{Kind: contract.Mac, MemoryGB: 16, FreeBytes: 5 << 30}
	pc := aPC(func(i *Info) { i.FreeBytes, i.Cards[0].MemoryGB = 3<<30, 8 })
	for _, c := range []struct {
		info        Info
		bytes       uint64
		fits, could bool
	}{
		{mac, 3 << 30, true, true}, {mac, 4 << 30, false, true}, {mac, 14 << 30, false, true}, {mac, 15 << 30, false, false},
		{pc, 3 << 30, true, true}, {pc, 7 << 30, true, true}, {pc, 8 << 30, false, false}, {Info{Kind: contract.Linux}, 1, false, false},
	} {
		if c.info.Fits(c.bytes) != c.fits || c.info.Could(c.bytes) != c.could {
			t.Errorf("%s with %d GB: fits %v, could %v", c.info.Kind, c.bytes>>30, c.info.Fits(c.bytes), c.info.Could(c.bytes))
		}
	}
}

func TestTheMemoryItWasSoldWith(t *testing.T) {
	for total, want := range map[uint64]int{16 << 30: 16, 16_277_000 << 10: 16, 33_200_000_000: 32, 67_200_000_000: 64, 8_188 << 20: 8, 24_564 << 20: 24, 512 << 20: 1, 40 << 30: 40, 13_900 << 20: 14} {
		if got := gigabytes(total); got != want {
			t.Errorf("%d bytes are %d GB, want %d", total, got, want)
		}
	}
}
