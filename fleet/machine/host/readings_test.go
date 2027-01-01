package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// aFolder is a Linux of a test, as the files in which it describes itself.
func aFolder(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		path := filepath.Join(root, name)
		if os.MkdirAll(filepath.Dir(path), 0700) != nil || os.WriteFile(path, []byte(text), 0600) != nil {
			t.Fatal("fixture")
		}
	}
	return root
}

func says(text string, err error) func(context.Context, string, ...string) (string, error) {
	return func(context.Context, string, ...string) (string, error) { return text, err }
}

func TestALinuxReadsItself(t *testing.T) {
	desktop := map[string]string{
		"/etc/os-release": "NAME=\"Ubuntu\"\nID=ubuntu\nVERSION_ID=\"24.04\"\n",
		"/proc/meminfo":   "MemTotal:       65701880 kB\nMemFree:          123 kB\nMemAvailable:   41943040 kB\n",
		"/proc/cpuinfo":   "processor\t: 0\nmodel name\t: AMD Ryzen 9 7950X 16-Core Processor\nprocessor\t: 1\nmodel name\t: other\n",

		"/run/systemd/system/x":                                 "",
		"/sys/fs/cgroup/cgroup.controllers":                     "cpuset cpu io memory hugetlb pids rdma misc\n",
		"/sys/bus/pci/devices/0000:01:00.0/class":               "0x030000\n",
		"/sys/bus/pci/devices/0000:01:00.0/vendor":              "0x10de\n",
		"/sys/bus/pci/devices/0000:09:00.0/class":               "0x030000\n",
		"/sys/bus/pci/devices/0000:09:00.0/vendor":              "0x1002\n",
		"/sys/bus/pci/devices/0000:09:00.0/mem_info_vram_total": "17163091968\n",
		"/sys/bus/pci/devices/0000:00:1f.0/class":               "0x060100\n",
		"/sys/bus/pci/devices/0000:00:1f.0/vendor":              "0x10de\n",
		// A mouse that runs low is no computer on battery.
		"/sys/class/power_supply/hidpp_battery_0/type":   "Battery\n",
		"/sys/class/power_supply/hidpp_battery_0/scope":  "Device\n",
		"/sys/class/power_supply/hidpp_battery_0/status": "Discharging\n",
	}
	root := aFolder(t, desktop)
	disk := func() (uint64, error) { return 300 << 30, nil }
	m := machineFiles{root: root, run: says("NVIDIA GeForce RTX 4090, 24564, 550.54.14\n", nil), disk: disk}
	want := Info{Kind: contract.Linux, Chip: "AMD Ryzen 9 7950X", System: "Ubuntu 24.04", Systemd: true, Distribution: "ubuntu", MemoryGB: 64, FreeBytes: 40 << 30, DiskBytes: 300 << 30,
		Cards: []Card{{Maker: NVIDIA, Name: "NVIDIA GeForce RTX 4090", MemoryGB: 24, Driver: "550.54.14"}, {Maker: AMD, Name: "AMD graphics card", MemoryGB: 16, Driver: "amdgpu"}}}
	if got, err := m.inspect(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v\nwant %+v", got, err, want)
	}
	// A container can be kept to its share only where the system counts what it uses: not
	// with the older way of doing so, nor with a kernel that leaves the memory out.
	for counts, limits := range map[string]bool{"cpuset cpu io memory pids": true, "cpuset cpu io pids": false, "cpu memory": false, "": false} {
		controllers := filepath.Join(root, "/sys/fs/cgroup/cgroup.controllers")
		if err := os.WriteFile(controllers, []byte(counts+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if counts == "" {
			_ = os.Remove(controllers)
		}
		if got, _ := m.inspect(t.Context()); got.NoLimits == limits {
			t.Errorf("with %q: no limits %v", counts, got.NoLimits)
		}
	}
	// Everybody may use this one's graphics card, or there is none to use.
	if got, _ := m.inspect(t.Context()); got.CardClosed {
		t.Error("the card is closed")
	}
	if err := os.MkdirAll(filepath.Join(root, "dev"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dev/kfd"), nil, 0400); err != nil {
		t.Fatal(err)
	}
	// That right is about AMD's card, and the models run on NVIDIA's. Many processors
	// of AMD have a small one beside it.
	if got, _ := m.inspect(t.Context()); got.CardClosed {
		t.Error("it wants a right for a card that runs nothing")
	}
	// NVIDIA's card is there, and its driver is not: then AMD's is the one.
	m.run = says("", errors.New("no such program"))
	got, _ := m.inspect(t.Context())
	if len(got.Cards) != 2 || got.Cards[0].Driver != "" || got.Cards[0].Maker != NVIDIA {
		t.Errorf("%+v", got.Cards)
	}
	if !got.CardClosed && runtime.GOOS != "windows" && os.Getuid() != 0 {
		t.Error("nobody has said that the card is closed to this person")
	}
	// The processor and the graphics share the memory.
	m.run = says("NVIDIA GB10, [N/A], 580.95.05\n", nil)
	if got, _ := m.inspect(t.Context()); got.Cards[0].MemoryGB != 48 {
		t.Errorf("%+v", got.Cards)
	}

	laptop := aFolder(t, map[string]string{
		"/proc/meminfo":                       "MemTotal: 8000000 kB\nMemAvailable: 1048576 kB\n",
		"/sys/class/power_supply/AC/type":     "Mains\n",
		"/sys/class/power_supply/AC/online":   "0\n",
		"/sys/class/power_supply/BAT0/type":   "Battery\n",
		"/sys/class/power_supply/BAT0/status": "Discharging\n",
	})
	m = machineFiles{root: laptop, arm: true, run: says("", errors.New("none")), disk: disk}
	if got, err := m.inspect(t.Context()); err != nil || !got.OnBattery || got.Chip != contract.AnyARM || got.System != "Linux" || got.Systemd || got.MemoryGB != 8 || len(got.Cards) != 0 {
		t.Errorf("%+v %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(laptop, "/sys/class/power_supply/AC/online"), []byte("1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.inspect(t.Context()); got.OnBattery {
		t.Error("it is plugged in")
	}
	if _, err := (machineFiles{root: t.TempDir(), run: says("", nil), disk: disk}).inspect(t.Context()); err == nil {
		t.Error("a Linux that says nothing was read")
	}
}

func TestAWindowsReadsItself(t *testing.T) {
	w := windowsReadings{chip: "13th Gen Intel(R) Core(TM) i7-13700K", build: 26100, release: "24H2", product: "Windows 10 Pro", total: 34_100_000_000, free: 20 << 30, disk: 500 << 30, virtual: true,
		adapters:  []adapter{{name: "NVIDIA GeForce RTX 4070", maker: "NVIDIA", driver: "32.0.15.6636", memory: 12 << 30}, {name: "AMD Radeon RX 7900 XT", maker: "Advanced Micro Devices, Inc.", driver: "32.0.12033.1030", memory: 20 << 30}},
		nvidiaSMI: says("NVIDIA GeForce RTX 4070, 12282, 566.36\r\n", nil)}
	want := Info{Kind: contract.Windows, Chip: "Intel Core i7-13700K", System: "Windows 11 24H2", Build: 26100, MemoryGB: 32, FreeBytes: 20 << 30, DiskBytes: 500 << 30,
		Cards: []Card{{Maker: NVIDIA, Name: "NVIDIA GeForce RTX 4070", MemoryGB: 12, Driver: "566.36"}, {Maker: AMD, Name: "AMD Radeon RX 7900 XT", MemoryGB: 20, Driver: "32.0.12033.1030"}}}
	if got, err := w.info(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v\nwant %+v", got, err, want)
	}
	for _, c := range []struct {
		change func(*windowsReadings)
		says   string
	}{
		{func(w *windowsReadings) { w.build, w.release = 19045, "22H2" }, "Windows 10 22H2"},
		{func(w *windowsReadings) { w.server, w.product = true, "Windows Server 2025 Standard" }, "Windows Server 2025"},
		{func(w *windowsReadings) { w.release = "" }, "Windows 11"},
		{func(w *windowsReadings) { w.release = "Dev" }, "Windows 11"},
	} {
		other := w
		c.change(&other)
		if got, err := other.info(t.Context()); err != nil || got.System != c.says {
			t.Errorf("%q %v, want %q", got.System, err, c.says)
		}
	}
	// NVIDIA's own tool came with the driver only later, so this one is too old.
	old := w
	old.nvidiaSMI = says("", errors.New("no such program"))
	if got, _ := old.info(t.Context()); len(got.Cards) != 2 || got.Cards[0] != (Card{Maker: NVIDIA, Name: "NVIDIA GeForce RTX 4070"}) {
		t.Errorf("%+v", got.Cards)
	}
	// Windows keeps what the driver of a card has written that somebody took out.
	sold := w
	sold.adapters = []adapter{w.adapters[0], {name: w.adapters[1].name, maker: w.adapters[1].maker, driver: w.adapters[1].driver, memory: w.adapters[1].memory, gone: true}}
	if got, _ := sold.info(t.Context()); !reflect.DeepEqual(got.Cards, want.Cards[:1]) {
		t.Errorf("%+v", got.Cards)
	}
	off := w
	off.virtual = false
	if got, _ := off.info(t.Context()); !got.NoVirtual {
		t.Error("virtualization is off, and it does not say so")
	}
	off.arm = true
	if got, _ := off.info(t.Context()); got.NoVirtual {
		t.Error("on ARM nobody knows")
	}
	if _, err := (windowsReadings{nvidiaSMI: says("", nil)}).info(t.Context()); err == nil {
		t.Error("a Windows that says nothing was read")
	}
}
