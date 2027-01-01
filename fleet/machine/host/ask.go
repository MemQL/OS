package host

import (
	"context"
	"os/exec"
	"sync"
	"time"
)

// ask runs a program of the system and returns what it says. It gets no terminal,
// and no window opens for it.
func ask(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	quietly(cmd)
	out, err := cmd.Output()
	return string(out), err
}

// remembered asks once in ten minutes. A graphics card does not come or go, and
// asking for it can take a second and wake it. What did not work is tried sooner:
// somebody may be installing its driver.
type remembered struct {
	mu   sync.Mutex
	at   time.Time
	said string
	err  error
}

func (r *remembered) ask(ctx context.Context, name string, args ...string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	lasts := 10 * time.Minute
	if r.err != nil {
		lasts = time.Minute
	}
	if r.at.IsZero() || time.Since(r.at) > lasts {
		r.said, r.err = ask(ctx, name, args...)
		r.at = time.Now()
	}
	return r.said, r.err
}

func (r *remembered) forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.at = time.Time{}
}

var graphics remembered

// Forget has the next look at this machine ask everything anew.
func Forget() { graphics.forget() }
