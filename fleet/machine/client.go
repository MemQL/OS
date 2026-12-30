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

const Version = "1"
const Recommended = "qwen3.5:4b-q4_K_M"
const DefaultRuntime = "http://127.0.0.1:11434"

var (
	ErrRefused = errors.New("instance refused access (check pause, grants and revocation)")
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
	// Keep is told the tested models of a machine that offers any, whenever they
	// change.
	Keep   func([]Model)
	failed map[string]bool // digests of models that failed the test since the start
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
	v, err := url.Parse(runtime)
	if err != nil || v.Hostname() != "127.0.0.1" || v.Port() == "" || runtime != "http://"+v.Host {
		return nil, errRuntime
	}
	if inspect == nil {
		inspect = host.Inspect
	}
	return &Client{origin: "https://" + u.Host, runtime: runtime, remote: direct(roots), local: direct(nil), inspect: inspect}, nil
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
	timeout := 8 * time.Second
	switch path {
	case "work":
		timeout = 35 * time.Second
	case "joined":
		// Longer than the instance takes at most: its answer may hold the key, and
		// is given once.
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	b, err := json.Marshal(data)
	if err != nil || len(b) > 64<<10 {
		return errProtocol
	}
	r, err := http.NewRequestWithContext(ctx, "POST", c.origin+"/fleet/v1/"+path, bytes.NewReader(b))
	if err != nil {
		return errProtocol
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", "memql-fleet/"+Version)
	// A machine without a key is one that asks to be added.
	if !workstationPublic(path) && path != "pair" && path != "join" && path != "joined" {
		if !validKey.MatchString(key) {
			return ErrRefused
		}
		r.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := c.remote.Do(r)
	if err != nil {
		return ErrOffline
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return ErrRefused
	case 409:
		return errStale
	case 426:
		return errUpgrade
	case 501:
		return ErrNotHere
	case 200:
		if decode(res.Body, 64<<10, out, true) {
			return nil
		}
	default:
		if res.StatusCode == 429 && (path == "join" || path == "joined") {
			return ErrBusy
		}
		if res.StatusCode >= 500 || res.StatusCode == 429 {
			return ErrOffline
		}
	}
	return errProtocol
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
	h, err := c.checkHost(battery)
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
		if err := c.available(ctx, m, battery); err != nil {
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
