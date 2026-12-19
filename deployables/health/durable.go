package health

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A pending snapshot contains only the cumulative counters for one public
// site, writer and UTC hour. A replacement process replays the original
// writer ID, even if the interrupted database commit actually succeeded.
type pending struct {
	Writer string
	Key    Key
	Hour   Hour
}
type journal struct {
	root   string
	writer string
	save   func(context.Context, string, Key, Hour) error
}

// Durable persists before Observe returns. Database time is bounded. If an
// acknowledgement is missing the snapshot goes to the instance volume.
// Recovery and new writes may race because Save only advances a high-water mark.
func Durable(root, writer string, save func(context.Context, string, Key, Hour) error) (*Collector, error) {
	if !filepath.IsAbs(root) || writer == "" || save == nil {
		return nil, errors.New("request health needs a volume and writer")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return nil, errors.New("invalid health directory")
	}
	c := New(func(ctx context.Context, k Key, h Hour) error { return save(ctx, writer, k, h) })
	c.journal = &journal{root, writer, save}
	return c, nil
}

func (j *journal) queue(k Key, h Hour) error {
	data, err := json.Marshal(pending{j.writer, k, h})
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(j.root, ".writing-")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	target := filepath.Join(j.root, fmt.Sprintf("%x.pending", sha256.Sum256(data)))
	if err = os.Rename(name, target); err != nil {
		return err
	}
	dir, err := os.Open(j.root)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
func (j *journal) replay(ctx context.Context) {
	dir, err := os.Open(j.root)
	if err != nil {
		slog.Warn("Request health replay directory unavailable")
		return
	}
	defer dir.Close()
	for ctx.Err() == nil {
		entries, readErr := dir.ReadDir(128)
		for _, entry := range entries {
			if ctx.Err() != nil {
				return
			}
			if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".pending") {
				continue
			}
			file := filepath.Join(j.root, entry.Name())
			f, err := os.Open(file)
			if err != nil {
				continue
			}
			data, err := io.ReadAll(io.LimitReader(f, 4097))
			f.Close()
			var p pending
			if err != nil || len(data) > 4096 || fmt.Sprintf("%x.pending", sha256.Sum256(data)) != entry.Name() || json.Unmarshal(data, &p) != nil || p.Writer == "" || p.Hour.Requests < 1 || p.Key.At != p.Key.At.UTC().Truncate(time.Hour) {
				slog.Warn("Invalid request health snapshot retained")
				continue
			}
			if err = j.save(ctx, p.Writer, p.Key, p.Hour); err != nil {
				slog.Warn("Request health replay deferred")
				return
			}
			// Only this immutable, acknowledged copy can be retired.
			if err = os.Remove(file); err != nil && !os.IsNotExist(err) {
				slog.Warn("Request health acknowledgement deferred")
			}
		}
		if readErr != nil {
			return
		}
	}
}

func (c *Collector) persist(k Key, h Hour) {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	if err := c.save(ctx, k, h); err != nil {
		if err := c.journal.queue(k, h); err != nil {
			slog.Error("Request health storage and recovery volume unavailable")
			return
		}
		slog.Warn("Request health queued for recovery")
	}
	c.mu.Lock()
	if c.hours[k].Requests == h.Requests {
		delete(c.dirty, k)
	}
	c.mu.Unlock()
}
