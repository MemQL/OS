//go:build darwin && arm64 && cgo

package host

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security -framework IOKit
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <IOKit/ps/IOPowerSources.h>
#include <stdlib.h>
#include <string.h>
#include <sys/sysctl.h>

static int readCounter(const char *name, uint64_t *out) {
    union { uint32_t small; uint64_t wide; } n;
    size_t size = sizeof(n);
    if (sysctlbyname(name, &n, &size, NULL, 0)) return -1;
    if (size == sizeof(n.small)) *out = n.small;
    else if (size == sizeof(n.wide)) *out = n.wide;
    else return -1;
    return 0;
}

static int batteryStatus(void) {
    CFTypeRef state = IOPSCopyPowerSourcesInfo();
    if (!state) return -1;
    CFStringRef source = IOPSGetProvidingPowerSourceType(state);
    int status = -1;
    if (source) {
        if (CFEqual(source, CFSTR(kIOPMACPowerKey))) status = 0;
        if (CFEqual(source, CFSTR(kIOPMBatteryPowerKey)) ||
            CFEqual(source, CFSTR(kIOPMUPSPowerKey))) status = 1;
    }
    CFRelease(state);
    return status;
}

// The default macOS login Keychain is local. Do not request synchronized
// items, shared access groups or a command-line helper.
static OSStatus keyItem(const char *name, int action, const char *id, const void *secret,
                        int length, void *out, int capacity, int *used) {
    CFStringRef account = CFStringCreateWithCString(NULL, id, kCFStringEncodingUTF8);
    CFStringRef service = CFStringCreateWithCString(NULL, name, kCFStringEncodingUTF8);
    if (!account || !service) {
        if (account) CFRelease(account);
        if (service) CFRelease(service);
        return errSecParam;
    }
    CFMutableDictionaryRef query = CFDictionaryCreateMutable(NULL, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (!query) {
        CFRelease(account);
        CFRelease(service);
        return errSecAllocate;
    }
    CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
    CFDictionarySetValue(query, kSecAttrService, service);
    CFDictionarySetValue(query, kSecAttrAccount, account);
    CFRelease(account);
    CFRelease(service);
    OSStatus status = errSecParam;
    if (action == 1 && secret && length > 0) {
        CFDataRef data = CFDataCreate(NULL, secret, length);
        if (data) {
            CFDictionarySetValue(query, kSecValueData, data);
            status = SecItemAdd(query, NULL);
            CFRelease(data);
        }
    } else if (action == 2 && out) {
        CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
        CFDictionarySetValue(query, kSecMatchLimit, kSecMatchLimitOne);
        CFTypeRef result = NULL;
        status = SecItemCopyMatching(query, &result);
        if (status == errSecSuccess) {
            if (!result || CFGetTypeID(result) != CFDataGetTypeID() ||
                CFDataGetLength(result) > capacity) {
                status = errSecDecode;
            } else {
                *used = (int)CFDataGetLength(result);
                CFDataGetBytes(result, CFRangeMake(0, *used), out);
            }
        }
        if (result) CFRelease(result);
    } else if (action == 3) {
        status = SecItemDelete(query);
    }
    CFRelease(query);
    return status;
}
*/
import "C"

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

func inspectPlatform() (Info, error) {
	p := probe{text: syscall.Sysctl, counter: counter, disk: diskSpace, battery: powerSource}
	return p.inspect()
}

func counter(name string) (uint64, error) {
	n := C.CString(name)
	defer C.free(unsafe.Pointer(n))
	var value C.uint64_t
	if C.readCounter(n, &value) != 0 {
		return 0, errors.New("cannot read Mac memory counters")
	}
	return uint64(value), nil
}
func powerSource() (bool, error) {
	switch C.batteryStatus() {
	case 0:
		return false, nil
	case 1:
		return true, nil
	}
	return false, errors.New("cannot determine Mac power source")
}
func diskSpace() (uint64, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, errors.New("home directory unavailable")
	}
	path := os.Getenv("OLLAMA_MODELS")
	if path == "" {
		path = filepath.Join(home, ".ollama", "models")
	}
	if !filepath.IsAbs(path) {
		return 0, errors.New("model directory must be absolute")
	}
	var stats syscall.Statfs_t
	for {
		err = syscall.Statfs(path, &stats)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.ENOENT) || path == "/" {
			return 0, errors.New("cannot measure model volume")
		}
		path = filepath.Dir(path)
	}
	size := uint64(stats.Bsize)
	if size == 0 || stats.Bavail > ^uint64(0)/size {
		return 0, errors.New("invalid model volume reading")
	}
	return size * stats.Bavail, nil
}

func platformKey(service string, op keyAction, id string, data []byte) ([]byte, error) {
	name := C.CString(service)
	defer C.free(unsafe.Pointer(name))
	account := C.CString(id)
	defer C.free(unsafe.Pointer(account))
	var used C.int
	var out []byte
	if op == get {
		out = make([]byte, maxSecret)
	}
	status := C.keyItem(name, C.int(op), account, unsafe.Pointer(unsafe.SliceData(data)), C.int(len(data)), unsafe.Pointer(unsafe.SliceData(out)), C.int(len(out)), &used)
	switch status {
	case C.errSecSuccess:
		return out[:int(used)], nil
	case C.errSecItemNotFound:
		return nil, os.ErrNotExist
	case C.errSecDuplicateItem:
		return nil, os.ErrExist
	default:
		clear(out)
		return nil, errKey
	}
}

func platformAgent() (agent, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return agent{}, ErrLogin
	}
	return agent{home: home, uid: os.Getuid(), run: launchctl}, nil
}

// A fixed executable and argument vector keep login management independent
// of the user's shell, PATH and environment. No diagnostic output is retained.
func launchctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/launchctl", args...)
	cmd.Env = []string{}
	err := cmd.Run()
	var exit *exec.ExitError
	if len(args) == 2 && args[0] == "print" && errors.As(err, &exit) && (exit.ExitCode() == 113 || exit.ExitCode() == int(syscall.ESRCH)) {
		return os.ErrNotExist
	}
	return err
}
