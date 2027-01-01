package host

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	kernel32     = windows.NewLazySystemDLL("kernel32.dll")
	memoryStatus = kernel32.NewProc("GlobalMemoryStatusEx")
	powerStatus  = kernel32.NewProc("GetSystemPowerStatus")
)

func inspectPlatform() (Info, error) {
	var memory struct {
		length, load                               uint32
		total, free, page, freePage, virtual, left uint64
		extended                                   uint64
	}
	memory.length = uint32(unsafe.Sizeof(memory))
	if ok, _, _ := memoryStatus.Call(uintptr(unsafe.Pointer(&memory))); ok == 0 {
		return Info{}, errors.New("cannot read the memory")
	}
	disk, _ := diskSpace() // nothing on a drive that is not plugged in
	version := windows.RtlGetVersion()
	const (
		current = `SOFTWARE\Microsoft\Windows NT\CurrentVersion`
		desktop = 1 // VER_NT_WORKSTATION
	)
	return windowsReadings{
		arm: runtime.GOARCH == "arm64", chip: text(`HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "ProcessorNameString"),
		build: int(version.BuildNumber), release: text(current, "DisplayVersion"), product: text(current, "ProductName"),
		server: version.ProductType != desktop, total: memory.total, free: memory.free, disk: disk,
		battery: onBattery(), virtual: virtual(), adapters: adapters(), nvidiaSMI: graphics.ask,
	}.info(context.Background())
}

func text(path, name string) string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	value, _, _ := key.GetStringValue(name)
	return strings.TrimSpace(value)
}

func onBattery() bool {
	var status struct {
		line, flag, percent, saver byte
		left, full                 uint32
	}
	ok, _, _ := powerStatus.Call(uintptr(unsafe.Pointer(&status)))
	return ok != 0 && status.line == 0
}

// Room is what is free on the disk that a folder is on, or will be.
func Room(path string) (uint64, error) {
	if !filepath.IsAbs(path) {
		return 0, errors.New("model directory must be absolute")
	}
	volume, err := windows.UTF16PtrFromString(filepath.VolumeName(path) + `\`)
	if err != nil {
		return 0, err
	}
	var free, total, all uint64
	if err := windows.GetDiskFreeSpaceEx(volume, &free, &total, &all); err != nil {
		return 0, errors.New("cannot measure model volume")
	}
	return free, nil
}

// virtual is whether the processor's virtualization is there to use. Where
// something uses it already, as WSL does, Windows no longer says so by itself.
var virtual = sync.OnceValue(func() bool {
	const switchedOn = 21 // PF_VIRT_FIRMWARE_ENABLED
	if runtime.GOARCH == "arm64" || windows.IsProcessorFeaturePresent(switchedOn) {
		return true
	}
	said, err := ask(context.Background(), "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "(Get-CimInstance Win32_ComputerSystem).HypervisorPresent")
	return err != nil || strings.TrimSpace(said) != "False"
})

const classes = `SYSTEM\CurrentControlSet\Control\Class\`

// adapters are the graphics cards with a driver, from where each writes down what
// it found.
func adapters() []adapter {
	display := windows.GUID{Data1: 0x4d36e968, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18}}
	class := classes + display.String()
	here := present(&display)
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, class, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer key.Close()
	names, _ := key.ReadSubKeyNames(-1)
	var found []adapter
	for _, name := range names {
		card, err := registry.OpenKey(registry.LOCAL_MACHINE, class+`\`+name, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		a := adapter{name: value(card, "DriverDesc"), maker: value(card, "ProviderName"), driver: value(card, "DriverVersion")}
		a.gone = len(here) > 0 && !here[strings.ToLower(class+`\`+name)]
		if a.memory, _, err = card.GetIntegerValue("HardwareInformation.qwMemorySize"); err == nil {
			found = append(found, a)
		}
		card.Close()
	}
	return found
}

// present are the devices of a class that are in the computer now, each by where its
// driver writes.
func present(class *windows.GUID) map[string]bool {
	devices, err := windows.SetupDiGetClassDevsEx(class, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return nil
	}
	defer devices.Close()
	here := map[string]bool{}
	for i := 0; ; i++ {
		device, err := devices.EnumDeviceInfo(i)
		if err != nil {
			return here // there are no more
		}
		if where, err := devices.DeviceRegistryProperty(device, windows.SPDRP_DRIVER); err == nil {
			here[strings.ToLower(classes+fmt.Sprint(where))] = true
		}
	}
}

func value(key registry.Key, name string) string {
	s, _, _ := key.GetStringValue(name)
	return strings.TrimSpace(s)
}

// A key on Windows is in a file of its folder, sealed for the person (Seal), so
// that it goes with the folder (local.FileVault).
func platformKey(string, keyAction, string, []byte) ([]byte, error) { return nil, errUnsupported }

// Seal makes data unreadable for everybody but this person on this machine, and
// Unseal takes it back.
func Seal(data []byte) ([]byte, error) { return protect(data, true) }

func Unseal(data []byte) ([]byte, error) { return protect(data, false) }

func protect(data []byte, seal bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, errKey
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, errKey
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	secret := unsafe.Slice(out.Data, out.Size)
	defer clear(secret)
	return append([]byte(nil), secret...), nil
}

func platformStay() string { return "" }

func platformLogin(name string) (login, error) {
	return startup{job: name, list: runKey{}, start: background}, nil
}

// background starts a program without a window that outlives this one.
func background(executable string, args ...string) error {
	cmd := exec.Command(executable, args...)
	cmd.Dir = filepath.Dir(executable)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_BREAKAWAY_FROM_JOB}
	err := cmd.Start()
	if err != nil {
		// The window's own job may not let a program out.
		cmd = exec.Command(executable, args...)
		cmd.Dir = filepath.Dir(executable)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
		err = cmd.Start()
	}
	if err != nil {
		return err
	}
	return cmd.Process.Release()
}

// runKey is the person's own list in the registry.
type runKey struct{}

const runPath = `Software\Microsoft\Windows\CurrentVersion\Run`

func (runKey) get(name string) (string, bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, runPath, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer key.Close()
	line, _, err := key.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	return line, err == nil, err
}
func (runKey) set(name, line string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue(name, line)
}
func (runKey) remove(name string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, runPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.DeleteValue(name)
}
