// Package health counts public requests. It accepts no request headers,
// addresses, paths, query parameters, identifiers of people or browser data.
package health

import (
	"context"
	"errors"
	"log/slog"
	"math/bits"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MemQL/Engine/core/common"
)

// A time window is data only. Consumers choose how to present it.
type Summary struct {
	Periods []Window `json:"windows"`
}

// Sampling explains why a comparison is withheld. It contains only
// aggregate interval counts for the selected measure within the read scope.
type Sampling struct {
	Unit          string `json:"unit"`
	Observed      int    `json:"observed"`
	Possible      int    `json:"possible"`
	Previous      int    `json:"previous"`
	PriorPossible int    `json:"priorPossible"`
}

func (s Sampling) complete() bool {
	return s.Observed == s.Possible && s.Previous == s.PriorPossible
}

type Window struct {
	Sampling      *Sampling         `json:"sampling,omitempty"`
	Start         string            `json:"start"`
	Through       string            `json:"through"`
	PreviousStart string            `json:"previousStart,omitempty"`
	PreviousEnd   string            `json:"previousEnd,omitempty"`
	VisitorPages  *WindowPage       `json:"visitorPages,omitempty"`
	PageStart     int               `json:"pageStart,omitempty"`
	PageTotal     int               `json:"pageTotal,omitempty"`
	NextPages     string            `json:"nextPages,omitempty"`
	Ranks         map[string][]Rank `json:"ranks,omitempty"`
	ID            string            `json:"interval"`
	Counters      []Total           `json:"totals"`
	Series        []Measurement     `json:"measures"`
}
type WindowPage struct {
	PageStart int    `json:"pageStart,omitempty"`
	PageTotal int    `json:"pageTotal,omitempty"`
	NextPages string `json:"nextPages,omitempty"`
}

func (w *Window) previous(prior Window) {
	w.PreviousStart, w.PreviousEnd = prior.Start, prior.Through
}

type Total struct {
	ID     string   `json:"id"`
	Label  string   `json:"label"`
	Before *float64 `json:"before,omitempty"`
	Value  *float64 `json:"value"`
	Unit   string   `json:"unit,omitempty"`
}
type Measurement struct {
	ID     string   `json:"id"`
	Label  string   `json:"label"`
	Unit   string   `json:"unit,omitempty"`
	Points []Bucket `json:"points"`
	Before []Bucket `json:"before,omitempty"`
}
type Bucket struct {
	At    string   `json:"at"`
	Value *float64 `json:"value"`
}
type Hour struct {
	Classified, Bots                 int64
	Requests, Errors, Missing, Bytes int64
	Durations                        [32]int64
	Updated                          time.Time
}

func (h *Hour) Add(status int, size int64, elapsed time.Duration) {
	h.Requests++
	if status >= 500 {
		h.Errors++
	}
	if status == 404 {
		h.Missing++
	}
	h.Bytes += size
	ms := max(int64(1), (max(time.Duration(1), elapsed)-1).Milliseconds()+1)
	h.Durations[min(31, bits.Len64(uint64(ms-1)))]++
}

func (h *Hour) Merge(other Hour) {
	h.Requests += other.Requests
	h.Classified += other.Classified
	h.Bots += other.Bots
	h.Errors += other.Errors
	h.Missing += other.Missing
	h.Bytes += other.Bytes
	for i, n := range other.Durations {
		h.Durations[i] += n
	}
	if other.Updated.After(h.Updated) {
		h.Updated = other.Updated
	}
}

func (h Hour) hasDurations() bool {
	var count int64
	for _, n := range h.Durations {
		count += n
	}
	return count == h.Requests
}

func (h Hour) value(id string) *float64 {
	if h.Requests == 0 {
		return nil
	}
	var n int64
	switch id {
	case "bots":
		if h.Classified != h.Requests {
			return nil
		}
		n = h.Bots
	case "requests":
		n = h.Requests
	case "errors":
		n = h.Errors
	case "missing":
		n = h.Missing
	case "bytes":
		n = h.Bytes
	case "p95", "median":
		if !h.hasDurations() {
			return nil
		}
		target := (h.Requests*95 + 99) / 100
		if id == "median" {
			target = (h.Requests + 1) / 2
		}
		for i, c := range h.Durations {
			target -= c
			if target <= 0 {
				n = 1 << i
				break
			}
		}
		if n == 0 {
			return nil
		}
	}
	v := float64(n)
	return &v
}

// Start at a UTC bucket boundary. A rolling year has two partial end
// months. Clamp February 29 rather than letting it roll into March.
func windowStart(now time.Time, id string) time.Time {
	now = now.UTC()
	switch id {
	case "day":
		return now.Truncate(time.Hour).Add(-23 * time.Hour)
	case "twelve-months":
		last := time.Date(now.Year()-1, now.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
		return time.Date(now.Year()-1, now.Month(), min(now.Day(), last), 0, 0, 0, 0, time.UTC)
	}
	days := map[string]int{"week": 7, "month": 30, "quarter": 90}[id]
	return now.Truncate(24*time.Hour).AddDate(0, 0, 1-days)
}

// Compare disjoint periods. Only the minimum timestamp changes, never
// retention or the number of rows a read may materialize.
func comparisonStart(now time.Time) time.Time {
	return windowStart(windowStart(now, "twelve-months").Add(-time.Nanosecond), "twelve-months")
}

// Report keeps unknown buckets missing. The first of the thirteen monthly
// buckets starts one year ago today. The current bucket is still open.
func Report(hours map[time.Time]Hour, now time.Time, metric string) (Summary, error) {
	f, err := report(hours, now, metric)
	if err != nil {
		return f, err
	}
	// Withhold an incomplete comparison. A missing observation does not
	// establish that an hour had zero requests.
	now = now.UTC()
	for i, window := range f.Periods {
		start := windowStart(now, window.ID)
		previous := start.Add(-time.Nanosecond)
		beforeStart := windowStart(previous, window.ID)
		sample := Sampling{Unit: "hour", Possible: int(now.Sub(start)/time.Hour) + 1, PriorPossible: int(start.Sub(beforeStart) / time.Hour)}
		complete, classified, timed := true, true, true
		for at := beforeStart; !at.After(now); at = at.Add(time.Hour) {
			h := hours[at]
			if h.Requests == 0 {
				complete = false
				continue
			}
			known, measured := h.Classified == h.Requests, h.hasDurations()
			classified = classified && known
			timed = timed && measured
			if (metric == "bots" && !known) || (metric == "latency" && !measured) {
				continue
			}
			if at.Before(start) {
				sample.Previous++
			} else {
				sample.Observed++
			}
		}
		if !sample.complete() {
			f.Periods[i].Sampling = &sample
		}
		if !complete {
			continue
		}
		comparable := func(id string) bool {
			switch id {
			case "bots":
				return classified
			case "median", "p95":
				return timed
			}
			return true
		}
		before, _ := report(hours, previous, metric)
		current, prior := &f.Periods[i], before.Periods[i]
		for j, c := range current.Counters {
			if comparable(c.ID) {
				current.Counters[j].Before = prior.Counters[j].Value
			}
		}
		for j, measure := range current.Series {
			if comparable(measure.ID) {
				current.Series[j].Before = prior.Series[j].Points
				current.previous(prior)
			}
		}
	}
	return f, nil
}
func report(hours map[time.Time]Hour, now time.Time, metric string) (Summary, error) {
	names := map[string]string{"requests": "Requests", "bots": "Likely bot requests", "errors": "Server errors", "missing": "Not found", "bytes": "Bytes served", "median": "Median (upper bound)", "p95": "P95 (upper bound)"}
	keys := []string{metric}
	unit := ""
	if metric == "latency" {
		keys = []string{"median", "p95"}
		unit = "ms"
	} else if names[metric] == "" || metric == "median" || metric == "p95" {
		return Summary{}, errors.New("unknown measure")
	}
	now = now.UTC()
	f := Summary{}
	for _, p := range []struct {
		id string
		n  int
	}{{"day", 24}, {"week", 7}, {"month", 30}, {"quarter", 90}, {"twelve-months", 13}} {
		period := Window{ID: p.id}
		buckets := make([]Hour, p.n)
		labels := make([]string, p.n)
		start := windowStart(now, p.id)
		period.Start = start.Format(time.RFC3339)
		period.Through = now.Format(time.RFC3339)
		var total Hour
		for i := range labels {
			labels[i] = start.AddDate(0, 0, i).Format("02 Jan")
			if p.id == "day" {
				labels[i] = start.Add(time.Duration(i) * time.Hour).Format("15:04")
			}
			if p.n == 13 {
				labels[i] = time.Date(start.Year(), start.Month()+time.Month(i), 1, 0, 0, 0, 0, time.UTC).Format("Jan 2006")
			}
		}
		for at, h := range hours {
			at = at.UTC()
			if at.Before(start) || at.After(now) {
				continue
			}
			i := int(at.Sub(start) / (24 * time.Hour))
			if p.id == "day" {
				i = int(at.Sub(start) / time.Hour)
			}
			if p.n == 13 {
				i = 12*(at.Year()-start.Year()) + int(at.Month()-start.Month())
			}
			buckets[i].Merge(h)
			total.Merge(h)
		}
		for _, k := range keys {
			period.Counters = append(period.Counters, Total{ID: k, Label: names[k], Value: total.value(k), Unit: unit})
			s := Measurement{ID: k, Label: names[k], Unit: unit}
			for i, b := range buckets {
				s.Points = append(s.Points, Bucket{At: labels[i], Value: b.value(k)})
			}
			period.Series = append(period.Series, s)
		}
		// Calculate every tile from this same snapshot. Only the requested
		// series goes over the wire. Keep the selected counters first.
		for _, k := range []string{"requests", "errors", "missing", "p95", "median", "bytes", "bots"} {
			if k == metric || metric == "latency" && (k == "median" || k == "p95") {
				continue
			}
			counter := Total{ID: k, Label: names[k], Value: total.value(k)}
			if k == "median" || k == "p95" {
				counter.Unit = "ms"
			}
			period.Counters = append(period.Counters, counter)
		}
		f.Periods = append(f.Periods, period)
	}
	return f, nil
}

type Key struct {
	Account, Site string
	At            time.Time
}
type Collector struct {
	journal           *journal
	mu                sync.Mutex
	hours             map[Key]Hour
	dirty             map[Key]bool
	save              func(context.Context, Key, Hour) error
	ready, stop, done chan struct{}
	running           atomic.Bool
	once              sync.Once
}

func New(save func(context.Context, Key, Hour) error) *Collector {
	return &Collector{hours: map[Key]Hour{}, dirty: map[Key]bool{}, save: save, ready: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{})}
}
func (c *Collector) Observe(account, site string, status int, size int64, elapsed time.Duration) {
	c.observe(account, site, status, size, elapsed, false, false)
}

func (c *Collector) ObserveClassified(account, site string, status int, size int64, elapsed time.Duration, bot bool) {
	c.observe(account, site, status, size, elapsed, true, bot)
}

func (c *Collector) observe(account, site string, status int, size int64, elapsed time.Duration, classified, bot bool) {
	if account == "" || site == "" {
		return
	}
	now := time.Now().UTC()
	k := Key{account, site, now.Truncate(time.Hour)}
	c.mu.Lock()
	h, exists := c.hours[k]
	if !exists && len(c.hours) >= 16384 {
		c.mu.Unlock()
		slog.Error("Request health capacity reached")
		return
	}
	h.Add(status, size, elapsed)
	if classified {
		h.Classified++
		if bot {
			h.Bots++
		}
	}
	h.Updated = now
	c.hours[k] = h
	c.dirty[k] = true
	c.mu.Unlock()
	if c.journal != nil {
		c.persist(k, h)
	}
}
func (c *Collector) flush(ctx context.Context, now time.Time) {
	c.mu.Lock()
	pending := map[Key]Hour{}
	for k, h := range c.hours {
		if c.dirty[k] {
			pending[k] = h
		} else if k.At.Before(now.Truncate(time.Hour)) {
			delete(c.hours, k)
		}
	}
	c.mu.Unlock()
	if c.journal != nil {
		c.journal.replay(ctx)
	}
	for k, h := range pending {
		if err := c.save(ctx, k, h); err != nil {
			slog.Warn("Request health flush failed")
			return
		}
		c.mu.Lock()
		if c.hours[k].Requests == h.Requests {
			delete(c.dirty, k)
		}
		c.mu.Unlock()
	}
}
func (c *Collector) Start(context.Context) {
	c.running.Store(true)
	close(c.ready)
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		defer close(c.done)
		defer c.running.Store(false)
		for {
			last := false
			select {
			case <-t.C:
			case <-c.stop:
				last = true
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			c.flush(ctx, time.Now().UTC())
			cancel()
			if last {
				return
			}
		}
	}()
}
func (c *Collector) Stop(ctx context.Context) {
	c.once.Do(func() { close(c.stop) })
	select {
	case <-ctx.Done():
	case <-c.done:
	}
}
func (c *Collector) Ready() <-chan struct{}              { return c.ready }
func (c *Collector) IsRunning() bool                     { return c.running.Load() }
func (c *Collector) ComponentName() common.ComponentName { return "public-request-health" }
func (c *Collector) Order() int                          { return 80 }
