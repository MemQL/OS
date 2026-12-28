package machine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/MemQL/OS/fleet/machine/host"
)

var tag = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]*:[a-zA-Z0-9][a-zA-Z0-9._+-]*$`)
var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (c *Client) checkHost(battery bool) (host.Info, error) {
	h, e := c.inspect()
	if e != nil || !host.Supported(h) {
		return h, errPlatform
	}
	if h.OnBattery && !battery {
		return h, errPower
	}
	if h.FreeBytes < 1<<30 {
		return h, ErrMemory
	}
	return h, nil
}

type runtimeModel struct {
	Name, Digest string
	Size         uint64
	Details      struct{ Format string }
	RemoteHost   string `json:"remote_host"`
	RemoteModel  string `json:"remote_model"`
}

func (c *Client) models(ctx context.Context, path string) ([]runtimeModel, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", c.runtime+path, nil)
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
	h, err := c.checkHost(battery)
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

// Spare is the memory that stays free beside a model.
const Spare = 2 << 30

// Re-check the digest before polling and after a held poll. Reserve memory
// even if the requested model is already resident.
func (c *Client) available(ctx context.Context, m Model, battery bool) error {
	h, err := c.checkHost(battery)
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
	loaded, err := c.models(ctx, "/api/ps")
	if err != nil {
		return err
	}
	for _, v := range loaded {
		if v.Name == m.Name && v.Digest == m.Digest {
			return nil
		}
	}
	if h.FreeBytes < m.Bytes+Spare {
		return ErrMemory
	}
	return nil
}
