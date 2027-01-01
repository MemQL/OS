// Package machine is the outbound-only Fleet inference worker.
package machine

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

const Version = "2"
const Recommended = "qwen3.5:4b-q4_K_M"
const DefaultRuntime = "http://127.0.0.1:11434"

var (
	ErrRefused = errors.New("instance refused access (check pause, grants and revocation)")
	// ErrPaused and ErrGone are what the person did on the instance's page.
	ErrPaused  = errors.New("paused on the instance")
	ErrGone    = errors.New("removed on the instance")
	ErrOffline = errors.New("instance unreachable")
	ErrNotHere = errors.New("no machine can be added there") // nobody can approve one
	// ErrBusy is also ErrOffline: a machine that is asking already goes on.
	ErrBusy     = fmt.Errorf("%w: too many requests", ErrOffline)
	errStale    = errors.New("call no longer assigned")
	errProtocol = errors.New("unexpected instance reply")
	errRuntime  = errors.New("local runtime unavailable")
	errModels   = errors.New("choose installed local GGUF models by exact tag")
	errPower    = errors.New("waiting for external power")
	ErrMemory   = errors.New("waiting for available memory")
	errPlatform = errors.New("requires Apple Silicon, macOS 13 or later and at least 16 GiB")
	ErrTest     = errors.New("local model failed its structured self-test")
	errUpgrade  = errors.New("instance requires a newer Fleet client")
	validKey    = regexp.MustCompile(`^flm_[A-Za-z0-9_-]{43}$`)
	validID     = regexp.MustCompile(`^[A-Za-z0-9_-]{24}$`)
	validCode   = regexp.MustCompile(`^[A-Z2-7]{8}$`)
)

type Settings struct {
	Instance     string  `json:"instance"`
	ID           string  `json:"id"`
	Models       []Model `json:"models"`
	AllowBattery bool    `json:"allowBattery"`
	// AnyModel lets the machine offer every eligible model of its runtime,
	// those that come later too. Models are then the ones that passed the test.
	AnyModel bool `json:"anyModel,omitempty"`
}
type Model struct {
	Name   string  `json:"name"`
	Digest string  `json:"digest"`
	Bytes  uint64  `json:"bytes"`
	Speed  float64 `json:"speed"`
}
type Client struct {
	origin, runtime string
	remote, local   *http.Client
	inspect         func() (host.Info, error)
	// Cockpit identifies the running Cockpit program on its work polls.
	// Set it before starting the worker. Other Fleet clients leave it false.
	Cockpit bool
	// ExtensionAgents lets Cockpit report installed headless agents. A lease
	// from the paired instance is required separately for each invocation.
	ExtensionAgents bool
	extensions      extensionHost
	// Keep is told the tested models of a machine that offers any, whenever they
	// change.
	Keep   func([]Model)
	failed map[string]failure // models that failed the test since the start, by their digest
	// At is where the runtime answers right now, or "" when there is none yet. Without
	// it the runtime is always at the address that New was given.
	At func() string
	// Can is what this machine can do besides, or nil when nobody knows it yet. A
	// machine that has it stays in touch with its instance without any model.
	Can func() *contract.Ability
	// Glance is the same while a model is being tested, which takes minutes: the instance
	// goes on hearing how far this machine is. Without it, it hears nothing meanwhile.
	Glance func() *contract.Ability
	// Bench runs one command of a job in a workbench of its own, for at most this long. An
	// error is of the workbench. Without it this machine takes no jobs.
	Bench func(ctx context.Context, files []byte, step contract.Step, limit time.Duration) (contract.Done, error)
	// Rest is told when the instance has paused or removed this machine, and when it goes
	// on, so that nothing else goes on meanwhile.
	Rest    func(bool)
	resting bool
	// Report tells the instance of trouble with a model that does not answer as it
	// should, and returns the reference to it.
	Report    func(step string, err error) string
	reference string          // of that
	again     bool            // the person has done something about it
	busy      bool            // a model was not tested, as other programs use the memory
	more      bool            // a model was not tested, as its turn is still to come
	own       map[string]bool // the models that the runtime has loaded for this program
	last      string          // where the runtime answered last
	older     time.Time       // when the instance last did not understand what Can says
	jobless   time.Time       // when it last did not understand that there are jobs
}

// loopback is whether an address is one of this machine that nobody else reaches.
func loopback(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Hostname() == "127.0.0.1" && u.Port() != "" && address == "http://"+u.Host
}

// where the runtime answers.
func (c *Client) where() (string, error) {
	if c.At == nil {
		return c.runtime, nil
	}
	if at := c.At(); loopback(at) {
		c.last = at
		return at, nil
	}
	return "", errRuntime
}

func direct(roots *x509.CertPool) *http.Client {
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig:    &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		DisableCompression: true, IdleConnTimeout: time.Minute, MaxResponseHeaderBytes: 32 << 10,
	}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// New accepts one bare HTTPS origin and a literal loopback runtime. A nil
// certificate pool uses the system roots. Neither transport uses proxies.
func New(instance, runtime string, roots *x509.CertPool, inspect func() (host.Info, error)) (*Client, error) {
	u, err := url.Parse(instance)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.TrimSuffix(instance, "/") != "https://"+u.Host || strings.ContainsAny(u.Host, "%\\") || len(instance) > 384 {
		return nil, errors.New("supply the HTTPS origin of the instance without a path")
	}
	if !loopback(runtime) {
		return nil, errRuntime
	}
	if inspect == nil {
		inspect = host.Inspect
	}
	return &Client{origin: "https://" + u.Host, runtime: runtime, remote: direct(roots), local: direct(nil), inspect: inspect, own: map[string]bool{}, failed: map[string]failure{}}, nil
}

func (c *Client) Close() {
	c.remote.CloseIdleConnections()
	c.local.CloseIdleConnections()
}
func decode(r io.Reader, limit int64, out any, strict bool) bool {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(b)) > limit || !utf8.Valid(b) || contract.UniqueJSON(b) != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	if strict {
		d.DisallowUnknownFields()
	}
	return d.Decode(out) == nil
}
func (c *Client) post(ctx context.Context, path, key string, data, out any) error {
	timeout, limit := 8*time.Second, 64<<10
	switch {
	case strings.HasPrefix(path, "jobs/") && strings.HasSuffix(path, "/done"):
		timeout, limit = 30*time.Second, 1<<20 // with what the commands wrote
	case path == "work":
		timeout = 35 * time.Second
	case path == "joined":
		// Longer than the instance takes at most: its answer may hold the key, and
		// is given once.
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := c.send(ctx, path, key, data, limit)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if decode(res.Body, 64<<10, out, true) {
		return nil
	}
	return errProtocol
}

// send asks the instance, and returns its answer if it is one. Whoever gets that closes it.
func (c *Client) send(ctx context.Context, path, key string, data any, limit int) (*http.Response, error) {
	b, err := json.Marshal(data)
	if err != nil || len(b) > limit {
		return nil, errProtocol
	}
	r, err := http.NewRequestWithContext(ctx, "POST", c.origin+"/fleet/v1/"+path, bytes.NewReader(b))
	if err != nil {
		return nil, errProtocol
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", "memql-fleet/"+Version)
	// A machine without a key is one that asks to be added, or that has trouble with
	// that.
	if path != "pair" && path != "join" && path != "joined" && (path != "trouble" || key != "") {
		if !validKey.MatchString(key) {
			return nil, ErrRefused
		}
		r.Header.Set("Authorization", "Bearer "+key)
		if path == "work" && c.Cockpit {
			r.Header.Set(contract.CockpitVersionHeader, contract.CockpitVersion)
		}
	}
	res, err := c.remote.Do(r)
	if err != nil {
		return nil, ErrOffline
	}
	if res.StatusCode == 200 {
		return res, nil
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return nil, ErrRefused
	case http.StatusGone:
		return nil, ErrGone
	case http.StatusLocked:
		return nil, ErrPaused
	case 409:
		return nil, errStale
	case 426:
		return nil, errUpgrade
	case 501:
		return nil, ErrNotHere
	}
	if res.StatusCode == 429 && (path == "join" || path == "joined") {
		return nil, ErrBusy
	}
	if res.StatusCode >= 500 || res.StatusCode == 429 {
		return nil, ErrOffline
	}
	return nil, errProtocol
}

// Origin is the address of the instance.
func (c *Client) Origin() string { return c.origin }

// Tell writes trouble into the instance's log, and returns the reference to it. A
// machine without a key can do that too.
func (c *Client) Tell(ctx context.Context, key string, r contract.Report) (string, error) {
	var answer struct{ Reference string }
	if err := c.post(ctx, "trouble", key, r, &answer); err != nil {
		return "", err
	}
	if !contract.IsReference(answer.Reference) {
		return "", errProtocol
	}
	return answer.Reference, nil
}

func (c *Client) Bye(ctx context.Context, key string) error {
	var response struct{ OK bool }
	if err := c.post(ctx, "bye", key, struct{}{}, &response); err != nil {
		return err
	}
	if !response.OK {
		return errProtocol
	}
	return nil
}

// Setup does no downloading. Only ask for the single-use code once every
// explicitly selected model has passed its local check.
func (c *Client) Setup(ctx context.Context, name string, names []string, battery bool, code func() (string, error)) (Settings, string, error) {
	var empty Settings
	if strings.TrimSpace(name) == "" || len(name) > 120 || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return empty, "", errors.New("supply a short machine name")
	}
	if len(names) == 0 || len(names) > 100 {
		return empty, "", errModels
	}
	h, err := c.checkHost(ctx, battery)
	if err != nil {
		return empty, "", err
	}
	s := Settings{Instance: c.origin, AllowBattery: battery}
	list, err := c.Inventory(ctx)
	if err != nil {
		return empty, "", err
	}
	seen := map[string]bool{}
	for _, name := range names {
		m, ok := list[name]
		if !ok || seen[name] {
			return empty, "", errModels
		}
		seen[name] = true
		s.Models = append(s.Models, m)
	}
	for i, m := range s.Models {
		if err := c.available(ctx, m, battery, true); err != nil {
			return empty, "", err
		}
		speed, err := c.selfTest(ctx, m.Name)
		if err != nil {
			return empty, "", err
		}
		s.Models[i].Speed = speed
	}
	pin, err := code()
	if err != nil {
		return empty, "", errors.New("cannot read pairing code")
	}
	pin = strings.ToUpper(strings.TrimSpace(pin))
	if !validCode.MatchString(pin) {
		return empty, "", errors.New("invalid pairing code format")
	}
	var result struct{ ID, Key string }
	err = c.post(ctx, "pair", "", map[string]any{"name": name, "chip": h.Chip, "system": h.System, "memory": h.MemoryGB, "version": Version, "code": pin}, &result)
	if err != nil {
		return empty, "", err
	}
	if !validID.MatchString(result.ID) || !validKey.MatchString(result.Key) {
		return empty, "", errProtocol
	}
	s.ID = result.ID
	return s, result.Key, nil
}
