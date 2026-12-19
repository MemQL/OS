//go:build arm64 && cgo

package main

import "C"
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/host"
)

func cockpitSettings(s config) bool {
	if s.Login || s.FileKey || len(s.ID) != 24 || len(s.Models) != 1 || s.Models[0].Name != machine.Recommended {
		return false
	}
	c, err := machine.New(s.Instance, machine.DefaultRuntime, nil, host.Inspect)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
func cloudOff(b []byte) bool {
	var result struct{ Cloud struct{ Disabled bool } }
	return json.Unmarshal(b, &result) == nil && result.Cloud.Disabled
}

// Cockpit owns this runtime only for the lifetime of the inference session.
// Never reconfigure or fall back to a user's existing Ollama service.
func localRuntime(ctx context.Context, start func(context.Context, string) error) error {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	addr := listener.Addr().String()
	endpoint := "http://" + addr
	home, err := os.UserHomeDir()
	if err != nil {
		listener.Close()
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	const profile = `(version 1)(allow default)(deny network-outbound)(allow network-outbound (remote ip "localhost:*"))(allow network-outbound (remote unix-socket))`
	cmd := exec.Command("/usr/bin/sandbox-exec", "-p", profile, "/opt/homebrew/bin/ollama", "serve")
	cmd.Env = []string{"PATH=/opt/homebrew/bin:/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + os.TempDir(), "OLLAMA_HOST=" + addr, "OLLAMA_NO_CLOUD=1", "OLLAMA_NUM_PARALLEL=1", "OLLAMA_MAX_LOADED_MODELS=1", "OLLAMA_KEEP_ALIVE=2m"}
	listener.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); stop(); close(done) }()
	defer func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}()
	probe := http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i := 0; i < 80 && ctx.Err() == nil; i++ {
		time.Sleep(150 * time.Millisecond)
		resp, e := probe.Get(endpoint + "/api/status")
		if e != nil {
			continue
		}
		data, e := io.ReadAll(io.LimitReader(resp.Body, 8192))
		resp.Body.Close()
		if e != nil || resp.StatusCode != 200 || !cloudOff(data) {
			return errors.New("local runtime policy")
		}
		if ctx.Err() == nil {
			return start(ctx, endpoint)
		}
	}
	return errors.New("local runtime unavailable")
}

func cockpitDir() string {
	root, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(root, "MemQL", "Cockpit", "Inference")
}
func profileAt(dir string) (config, error) {
	var s config
	b, err := read(dir, "settings.json")
	if err != nil || json.Unmarshal(b, &s) != nil || !cockpitSettings(s) {
		return config{}, errPrivate
	}
	return s, nil
}

// CockpitPair receives one invitation over a private pipe. It never runs at login.
//
//export CockpitPair
func CockpitPair(origin *C.char) C.int {
	dir := cockpitDir()
	if privateDir(dir) != nil {
		return 1
	}
	lock, e := tryLock(dir)
	if e != nil {
		return 1
	}
	defer lock.Close()
	if _, e = os.Lstat(filepath.Join(dir, "settings.json")); !errors.Is(e, os.ErrNotExist) {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	instance := C.GoString(origin)
	result := C.int(2)
	err := localRuntime(ctx, func(ctx context.Context, url string) error {
		c, e := machine.New(instance, url, nil, host.Inspect)
		if e != nil {
			return e
		}
		defer c.Close()
		s, key, e := c.Setup(ctx, "Cockpit", []string{machine.Recommended}, true, func() (string, error) {
			fmt.Println("Ready for invitation")
			b := make([]byte, 8)
			defer clear(b)
			_, e := io.ReadFull(os.Stdin, b)
			return string(b), e
		})
		if e != nil {
			return e
		}
		result = 3
		v := host.Keychain{}
		cfg := config{Settings: s}
		if e = v.Put(cfg.account(), key); e != nil {
			return e
		}
		b, e := json.Marshal(cfg)
		if e == nil {
			e = write(dir, "settings.json", b, false)
		}
		if e != nil {
			_ = v.Delete(cfg.account())
		}
		return e
	})
	if err != nil {
		return result
	}
	return 0
}

var menu struct {
	sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

//export CockpitStart
func CockpitStart() C.int {
	menu.Lock()
	defer menu.Unlock()
	dir := cockpitDir()
	if menu.cancel != nil || privateDir(dir) != nil {
		return 1
	}
	lock, e := tryLock(dir)
	if e != nil {
		return 1
	}
	s, e := profileAt(dir)
	if e != nil {
		lock.Close()
		return 1
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	menu.cancel = stop
	menu.done = done
	_ = write(dir, "state", []byte("Connecting"), true)
	go func() {
		defer close(done)
		defer lock.Close()
		for ctx.Err() == nil {
			_ = supervise(ctx, dir, func(active context.Context) error {
				_ = write(dir, "state", []byte("Connecting"), true)
				key, e := (host.Keychain{}).Get(s.account())
				if e != nil {
					return e
				}
				return localRuntime(active, func(child context.Context, url string) error {
					c, e := machine.New(s.Instance, url, nil, host.Inspect)
					if e != nil {
						return e
					}
					defer c.Close()
					return work(child, dir, c, s.Settings, key)
				})
			})
			if ctx.Err() != nil {
				return
			}
			_ = write(dir, "state", []byte("Waiting to reconnect"), true)
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
	return 0
}

//export CockpitPause
func CockpitPause(value C.int) C.int {
	dir := cockpitDir()
	if privateDir(dir) != nil {
		return 1
	}
	var err error
	if value != 0 {
		err = pause(dir)
	} else {
		err = resume(dir)
	}
	if err != nil {
		return 1
	}
	return 0
}

//export CockpitStop
func CockpitStop() {
	menu.Lock()
	defer menu.Unlock()
	if menu.cancel != nil {
		menu.cancel()
		<-menu.done
		menu.cancel = nil
	}
}

//export CockpitCheck
func CockpitCheck() C.int {
	err := localRuntime(context.Background(), func(ctx context.Context, url string) error {
		c, e := machine.New("https://os.example.org", url, nil, host.Inspect)
		if e != nil {
			return e
		}
		defer c.Close()
		checked := false
		_, _, e = c.Setup(ctx, "Cockpit", []string{machine.Recommended}, true, func() (string, error) { checked = true; return "", errors.New("check only") })
		if checked && e != nil {
			return nil
		}
		return errors.New("model unavailable")
	})
	if err != nil {
		return 1
	}
	return 0
}
