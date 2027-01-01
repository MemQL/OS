package host

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// machineFiles reads a Linux from the files in which it describes itself. Tests
// have a folder of their own for root.
type machineFiles struct {
	root string
	arm  bool
	run  func(ctx context.Context, name string, args ...string) (string, error)
	disk func() (uint64, error)
}

func (m machineFiles) read(name string) string {
	b, err := os.ReadFile(filepath.Join(m.root, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (m machineFiles) inspect(ctx context.Context) (Info, error) {
	total, free := m.memory()
	if total == 0 {
		return Info{}, errors.New("empty memory reading")
	}
	disk, err := m.disk()
	if err != nil {
		return Info{}, err
	}
	kind := contract.AnyPC
	if m.arm {
		kind = contract.AnyARM
	}
	release := m.release()
	counts := strings.Fields(m.read("/sys/fs/cgroup/cgroup.controllers"))
	_, err = os.Stat(filepath.Join(m.root, "/run/systemd/system"))
	info := Info{
		Kind: contract.Linux, ARM: m.arm, Chip: contract.PlainChip(m.field("/proc/cpuinfo", "model name"), kind),
		System: contract.PlainLinux(release["ID"], release["VERSION_ID"]), Systemd: err == nil,
		Distribution: release["ID"], NoLimits: !slices.Contains(counts, "memory") || !slices.Contains(counts, "pids"),
		Cards: m.cards(ctx, gigabytes(total)), MemoryGB: gigabytes(total), FreeBytes: free, DiskBytes: disk, OnBattery: m.battery(),
	}
	card, _ := info.Card()
	info.CardClosed = card.Maker == AMD && m.closed()
	return info, nil
}

// field is the first value of a name in a file of lines such as "name : value".
func (m machineFiles) field(file, name string) string {
	f, err := os.Open(filepath.Join(m.root, file))
	if err != nil {
		return ""
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		if key, value, ok := strings.Cut(lines.Text(), ":"); ok && strings.TrimSpace(key) == name {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (m machineFiles) release() map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(m.read("/etc/os-release")) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[key] = strings.Trim(value, `"'`)
		}
	}
	return out
}

func (m machineFiles) memory() (total, free uint64) {
	number := func(name string) uint64 {
		digits, _, _ := strings.Cut(m.field("/proc/meminfo", name), " ")
		n, err := strconv.ParseUint(digits, 10, 53)
		if err != nil {
			return 0
		}
		return n << 10
	}
	return number("MemTotal"), number("MemAvailable")
}

// battery is whether it runs on its own battery. The battery of a mouse is none,
// and a computer without any is plugged in.
func (m machineFiles) battery() bool {
	supplies, _ := filepath.Glob(filepath.Join(m.root, "/sys/class/power_supply/*"))
	discharging := false
	for _, dir := range supplies {
		dir = strings.TrimPrefix(dir, m.root)
		if m.read(dir+"/scope") == "Device" {
			continue
		}
		if m.read(dir+"/type") != "Battery" {
			if m.read(dir+"/online") == "1" {
				return false
			}
			continue
		}
		discharging = discharging || m.read(dir+"/status") == "Discharging"
	}
	return discharging
}

// cards are NVIDIA's as its own tool lists them, and AMD's as the system does.
// memory is the machine's own, for a card that has none and shares it.
func (m machineFiles) cards(ctx context.Context, memory int) []Card {
	cards := nvidiaCards(ctx, m.run, memory)
	devices, _ := filepath.Glob(filepath.Join(m.root, "/sys/bus/pci/devices/*"))
	for _, dir := range devices {
		dir = strings.TrimPrefix(dir, m.root)
		// Class 03 is what shows a picture, or could.
		if !strings.HasPrefix(m.read(dir+"/class"), "0x03") {
			continue
		}
		switch m.read(dir + "/vendor") {
		case "0x10de":
			if len(cards) == 0 {
				cards = append(cards, Card{Maker: NVIDIA, Name: "NVIDIA graphics card"})
			}
		case "0x1002":
			card := Card{Maker: AMD, Name: "AMD graphics card"}
			if bytes, err := strconv.ParseUint(m.read(dir+"/mem_info_vram_total"), 10, 64); err == nil {
				card.MemoryGB, card.Driver = gigabytes(bytes), "amdgpu"
			}
			cards = append(cards, card)
		}
	}
	return cards
}

// closed is whether this person may not calculate with the AMD card that is there.
func (m machineFiles) closed() bool {
	f, err := os.OpenFile(filepath.Join(m.root, "/dev/kfd"), os.O_RDWR, 0)
	if err != nil {
		return errors.Is(err, os.ErrPermission)
	}
	f.Close()
	return false
}

// nvidiaCards asks nvidia-smi, which comes with NVIDIA's driver on every system.
func nvidiaCards(ctx context.Context, run func(context.Context, string, ...string) (string, error), memory int) []Card {
	said, err := run(ctx, "nvidia-smi", "--query-gpu=name,memory.total,driver_version", "--format=csv,noheader,nounits")
	if err != nil {
		return nil
	}
	var cards []Card
	for line := range strings.Lines(said) {
		part := strings.Split(strings.TrimSpace(line), ", ")
		if len(part) != 3 {
			continue
		}
		card := Card{Maker: NVIDIA, Name: part[0], Driver: part[2]}
		if megabytes, err := strconv.ParseUint(part[1], 10, 40); err == nil {
			card.MemoryGB = gigabytes(megabytes << 20)
		} else {
			// Such as [N/A]: the processor and the graphics use the same memory. A
			// quarter is left to the rest of the machine.
			card.MemoryGB = memory * 3 / 4
		}
		cards = append(cards, card)
	}
	return cards
}
