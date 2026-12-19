package measure

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Ollama struct {
	base   string
	client *http.Client
	poll   time.Duration
}

func NewOllama(base string, c *http.Client) *Ollama {
	return &Ollama{strings.TrimSuffix(base, "/"), c, 200 * time.Millisecond}
}
func (o *Ollama) request(ctx context.Context, path string, data any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	method := http.MethodGet
	var body io.Reader
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, o.base+"/api/"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := o.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		s, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return fmt.Errorf("%s: %s", res.Status, s)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(out)
}
func (o *Ollama) Version(ctx context.Context) (string, error) {
	var v struct{ Version string }
	err := o.request(ctx, "version", nil, &v)
	return v.Version, err
}
func (o *Ollama) Describe(ctx context.Context, name string) (Model, error) {
	var tags struct {
		Models []struct {
			Name string
			Size int64
		}
	}
	if err := o.request(ctx, "tags", nil, &tags); err != nil {
		return Model{}, err
	}
	for _, m := range tags.Models {
		if m.Name != name {
			continue
		}
		var show struct {
			Details struct {
				Format, Family string
				Params         string `json:"parameter_size"`
				Quant          string `json:"quantization_level"`
			}
			Capabilities []string
		}
		if err := o.request(ctx, "show", map[string]string{"model": name}, &show); err != nil {
			return Model{}, err
		}
		d := show.Details
		return Model{Name: name, Format: d.Format, Family: d.Family, Parameters: d.Params, Quantization: d.Quant, DiskBytes: m.Size, Capabilities: show.Capabilities}, nil
	}
	return Model{}, fmt.Errorf("missing local model %s", name)
}
func (o *Ollama) Loaded(ctx context.Context, name string) (Loaded, bool, error) {
	var ps struct {
		Models []struct {
			Name, Runner string
			Size         int64
			VRAM         int64 `json:"size_vram"`
			Tokens       int64 `json:"context_length"`
		}
	}
	if err := o.request(ctx, "ps", nil, &ps); err != nil {
		return Loaded{}, false, err
	}
	for _, m := range ps.Models {
		if m.Name == name {
			return Loaded{m.Size, m.VRAM, m.Tokens, m.Runner}, true, nil
		}
	}
	return Loaded{}, false, nil
}
func (o *Ollama) Unload(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if _, loaded, err := o.Loaded(ctx, name); err != nil || !loaded {
		return err
	}
	if err := o.request(ctx, "generate", map[string]any{"model": name, "keep_alive": 0}, new(any)); err != nil {
		return err
	}
	for {
		if _, loaded, err := o.Loaded(ctx, name); err != nil || !loaded {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(o.poll):
		}
	}
}
