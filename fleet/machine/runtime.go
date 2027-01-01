package machine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/OS/fleet/machine/host"
)

var tag = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]*:[a-zA-Z0-9][a-zA-Z0-9._+-]*$`)
var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// scarce is so little free memory that other programs need what is left.
const scarce = 1 << 30

// checkHost is whether this machine may work right now. While it may not, this
// program's own models are in nobody's way.
func (c *Client) checkHost(ctx context.Context, battery bool) (host.Info, error) {
	h, e := c.inspect()
	if e != nil || !host.Supported(h) {
		return h, errPlatform
	}
	if h.OnBattery && !battery {
		c.letGo(ctx)
		return h, errPower
	}
	enough := h.FreeBytes >= scarce
	if !enough && c.letGo(ctx) {
		h, enough = c.measure(ctx, func(h host.Info) bool { return h.FreeBytes >= scarce })
	}
	if !enough {
		return h, ErrMemory
	}
	return h, nil
}

// measure looks at this machine until there is enough, but not for long. A system
// takes a second or two until the memory of a model that has left counts as free.
func (c *Client) measure(ctx context.Context, enough func(host.Info) bool) (h host.Info, ok bool) {
	for range 40 {
		var err error
		if h, err = c.inspect(); err == nil && enough(h) {
			return h, true
		}
		if !sleep(ctx, 100*time.Millisecond) {
			break
		}
	}
	return h, false
}

type runtimeModel struct {
	Name, Digest string
	Size         uint64
	Details      struct{ Format string }
	RemoteHost   string `json:"remote_host"`
	RemoteModel  string `json:"remote_model"`
}

func (c *Client) models(ctx context.Context, path string) ([]runtimeModel, error) {
	at, err := c.where()
	if err != nil {
		return nil, err
	}
	return c.modelsAt(ctx, at, path)
}

func (c *Client) modelsAt(ctx context.Context, at, path string) ([]runtimeModel, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", at+path, nil)
	resp, err := c.local.Do(req)
	if err != nil {
		return nil, errRuntime
	}
	defer resp.Body.Close()
	var result struct{ Models []runtimeModel }
	if resp.StatusCode != 200 || !decode(resp.Body, 2<<20, &result, false) {
		return nil, errRuntime
	}
	return result.Models, nil
}
func (c *Client) Inventory(ctx context.Context) (map[string]Model, error) {
	list, err := c.models(ctx, "/api/tags")
	if err != nil {
		return nil, err
	}
	out := map[string]Model{}
	for _, m := range list {
		if len(m.Name) > 180 || !tag.MatchString(m.Name) || strings.Contains(strings.ToLower(m.Name), "cloud") || m.RemoteHost != "" || m.RemoteModel != "" || m.Details.Format != "gguf" || m.Size == 0 || m.Size > 1<<40 || !digest.MatchString(m.Digest) {
			continue
		}
		if _, ok := out[m.Name]; ok {
			return nil, errModels
		}
		out[m.Name] = Model{Name: m.Name, Digest: m.Digest, Bytes: m.Size}
	}
	return out, nil
}

// DownloadRecommended is only called after explicit local confirmation.
// No request from the instance can specify a download or reach this path.
func (c *Client) DownloadRecommended(ctx context.Context, battery bool) error {
	h, err := c.checkHost(ctx, battery)
	if err != nil {
		return err
	}
	if h.DiskBytes < 5<<30 {
		return errors.New("need 5 GiB free before downloading")
	}
	list, err := c.models(ctx, "/api/tags")
	if err != nil {
		return err
	}
	for _, m := range list {
		if m.Name == Recommended {
			return errModels
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	data, _ := json.Marshal(map[string]any{"model": Recommended, "stream": false})
	req, _ := http.NewRequestWithContext(ctx, "POST", c.runtime+"/api/pull", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	res, err := c.local.Do(req)
	if err != nil {
		return errRuntime
	}
	defer res.Body.Close()
	var status struct{ Status string }
	if res.StatusCode != 200 || !decode(res.Body, 8192, &status, false) || status.Status != "success" {
		return errRuntime
	}
	return nil
}

// loaded are the models that the runtime has in memory. It keeps one for some
// minutes after its last work.
func (c *Client) loaded(ctx context.Context) ([]runtimeModel, error) {
	at, err := c.where()
	if err != nil {
		return nil, err
	}
	return c.loadedAt(ctx, at)
}

func (c *Client) loadedAt(ctx context.Context, at string) ([]runtimeModel, error) {
	list, err := c.modelsAt(ctx, at, "/api/ps")
	if err == nil {
		maps.DeleteFunc(c.own, func(name string, _ bool) bool { return !holds(list, name) })
	}
	return list, err
}

func holds(list []runtimeModel, name string) bool {
	return slices.ContainsFunc(list, func(m runtimeModel) bool { return m.Name == name })
}

// letGo has the runtime free the memory of the models that it loaded for this
// program. Those that it loaded for another one stay. It returns whether there is
// more memory now.
func (c *Client) letGo(ctx context.Context) bool {
	if len(c.own) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	at, err := c.where()
	if err != nil {
		at = c.last // what knows it has ended before this program
	}
	for asked := false; ; asked = true {
		if _, err := c.loadedAt(ctx, at); err != nil {
			break
		}
		if len(c.own) == 0 {
			return asked
		}
		if !asked && !c.unload(ctx, at) || !sleep(ctx, 50*time.Millisecond) {
			break
		}
	}
	// What does not go is somebody else's by now, and counts as that.
	clear(c.own)
	return false
}

func (c *Client) unload(ctx context.Context, at string) bool {
	for name := range c.own {
		data, _ := json.Marshal(map[string]any{"model": name, "keep_alive": 0})
		req, _ := http.NewRequestWithContext(ctx, "POST", at+"/api/generate", bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		res, err := c.local.Do(req)
		if err != nil {
			return false
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			return false
		}
	}
	return true
}

// available is whether a model can work: it is the one that was tested, and there is
// memory for it. Some stays free, even if the model is loaded already. The memory of
// this program's other models counts as free, and when this one is to work now, they
// make room for it.
func (c *Client) available(ctx context.Context, m Model, battery, now bool) error {
	h, err := c.checkHost(ctx, battery)
	if err != nil {
		return err
	}
	models, err := c.Inventory(ctx)
	if err != nil {
		return err
	}
	cur, ok := models[m.Name]
	if !ok || cur.Digest != m.Digest || cur.Bytes != m.Bytes {
		return errModels
	}
	loaded, err := c.loaded(ctx)
	if err != nil {
		return err
	}
	then := h
	for _, v := range loaded {
		if v.Name == m.Name && v.Digest == m.Digest {
			return nil
		}
		if c.own[v.Name] {
			// The runtime does not count all that it holds.
			then.FreeBytes += max(v.Size, models[v.Name].Bytes)
		}
	}
	switch {
	case !then.Fits(m.Bytes):
		return ErrMemory
	case !now || h.Fits(m.Bytes):
		return nil
	case !c.letGo(ctx):
		return ErrMemory
	}
	if _, ok := c.measure(ctx, func(h host.Info) bool { return h.Fits(m.Bytes) }); !ok {
		return ErrMemory
	}
	return nil
}
