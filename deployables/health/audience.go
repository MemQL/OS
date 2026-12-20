package health

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Visitor is a daily random browser value. Event is a single page load.
// Only a site- and date-scoped digest of either is persisted.
type View struct {
	site                                              string
	Country                                           string    `json:"-"`
	At                                                time.Time `json:"-"`
	Visitor, Event, Page, Source, Device, Browser, OS string
}
type Rank struct {
	Label  string `json:"label"`
	Count  int    `json:"count"`
	Trend  []int  `json:"trend"`
	Before []int  `json:"before,omitempty"`
}

var opaque = regexp.MustCompile("^[a-f0-9]{32}$")
var publicPage = regexp.MustCompile("^/((pages|products|collections|policies)/[a-z0-9-]{1,70}|newsletter/thank-you|cart)?$")

func (a View) valid() bool {
	return opaque.MatchString(a.Visitor) && opaque.MatchString(a.Event) && publicPage.MatchString(a.Page) &&
		slices.Contains([]string{"Direct", "Internal", "Google", "Bing", "Facebook", "Instagram", "Linktree", "TikTok", "Other"}, a.Source) &&
		slices.Contains([]string{"Mobile", "Tablet", "Desktop"}, a.Device) &&
		slices.Contains([]string{"Edge", "Firefox", "Chrome", "Safari", "Other"}, a.Browser) &&
		slices.Contains([]string{"Android", "iOS", "macOS", "Windows", "Linux", "Other"}, a.OS)
}

func (s Store) CollectAudience(w http.ResponseWriter, r *http.Request, account, site string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" || account == "" || site == "" || r.URL.RawQuery != "" || r.Header.Get("Origin") != "https://"+r.Host || r.Header.Get("Sec-Fetch-Site") != "same-origin" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Sec-GPC") == "1" || r.Header.Get("DNT") == "1" || r.Header.Get("Cookie") != "" || r.Referer() != "" {
		http.NotFound(w, r)
		return
	}
	var v View
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 768))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || d.Decode(new(any)) != io.EOF || !v.valid() {
		http.Error(w, "invalid", 400)
		return
	}
	at := time.Now().UTC()
	digest := func(name, value string) string {
		h := sha256.Sum256([]byte(strings.Join([]string{account, site, at.Format(time.DateOnly), name, value}, "\x00")))
		return hex.EncodeToString(h[:])
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO deployables_audience(account_id,site_id,at,visitor,event,page,source,device,browser,os,country) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT DO NOTHING`, account, site, at.Truncate(time.Second), digest("visitor", v.Visitor), digest("event", v.Event), v.Page, v.Source, v.Device, v.Browser, v.OS, s.country(r))
	if err != nil {
		http.Error(w, "unavailable", 503)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var audienceMetrics = []string{"visitors", "visits", "views", "depth", "bounce"}
var labels = []string{"Visitors", "Visits", "Page views", "Views per visit", "Bounce rate"}

func AudienceMetric(metric string) bool { return slices.Contains(audienceMetrics, metric) }

type counts struct{ visitors, visits, views, bounces int }

func (c counts) values() []float64 {
	if c.views > 0 && c.visits == 0 {
		return []float64{float64(c.visitors), 0, float64(c.views), 0, 0}
	}
	if c.views == 0 {
		return nil
	}
	return []float64{float64(c.visitors), float64(c.visits), float64(c.views), math.Round(10*float64(c.views)/float64(c.visits)) / 10, math.Round(1000*float64(c.bounces)/float64(c.visits)) / 10}
}
func (c *counts) merge(b counts) {
	c.visitors += b.visitors
	c.visits += b.visits
	c.views += b.views
	c.bounces += b.bounces
}

// Store one bucket index per observation while counting. Allocate dense
// histories only for the top rows. The longest window has 90 buckets.
type observationBins map[string][]uint8

func (m observationBins) add(label string, j int) { m[label] = append(m[label], uint8(j)) }
func rank(m observationBins, n int) []Rank {
	return rankPage(m, n, &Window{}, pageCursor{})
}

// A continuation never identifies an account, website or URL. Always
// authorize and reconstruct the ranking. If its order changed, restart.
type pageCursor struct {
	visitors bool
	period   string
	offset   int
	order    string
}

var pagePattern = regexp.MustCompile(`^(day|week|month|quarter|twelve-months)\.([1-9][0-9]{0,5})\.([0-9a-f]{16})$`)

func parseCursor(s string) (pageCursor, error) {
	if s == "" {
		return pageCursor{}, nil
	}
	s, visitors := strings.CutPrefix(s, "visitors.")
	if m := pagePattern.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[2])
		if err == nil && n%99 == 0 && n < 250000 {
			return pageCursor{visitors, m[1], n, m[3]}, nil
		}
	}
	return pageCursor{}, errors.New("invalid page continuation")
}

func rankPage(m observationBins, n int, w *Window, c pageCursor) []Rank {
	a := []Rank{}
	for k, v := range m {
		a = append(a, Rank{Label: k, Count: len(v)})
	}
	sort.Slice(a, func(i, j int) bool {
		if a[i].Count != a[j].Count {
			return a[i].Count > a[j].Count
		}
		return a[i].Label < a[j].Label
	})
	// Only public paths can have more than 100 distinct values.
	if len(a) > 100 {
		h := sha256.New()
		for _, r := range a {
			h.Write([]byte(r.Label))
			h.Write([]byte{0})
		}
		order := hex.EncodeToString(h.Sum(nil)[:8])
		w.PageTotal = len(a)
		if c.period == w.ID && c.order == order && c.offset < len(a) {
			w.PageStart = c.offset
		}
		stop := min(len(a), w.PageStart+99)
		if stop < len(a) {
			w.NextPages = fmt.Sprintf("%s.%d.%s", w.ID, stop, order)
		}
		if w.PageStart != 0 {
			a = a[w.PageStart:stop]
		} else {
			rest := Rank{Label: "Other pages", Trend: make([]int, n)}
			for _, entry := range a[99:] {
				rest.Count += entry.Count
				for _, j := range m[entry.Label] {
					rest.Trend[j]++
				}
			}
			a = append(a[:99], rest)
		}
	}
	top := a
	for i := range top {
		if top[i].Trend != nil {
			continue
		}
		top[i].Trend = make([]int, n)
		for _, j := range m[top[i].Label] {
			top[i].Trend[j]++
		}
	}
	return top
}

// The rows arrive ordered by time. Count visitors once per UTC day.
// Attribute a visit and its bounce to the bucket of the first page.
func audienceReport(rows []View, now time.Time, metric string) Summary {
	return audienceWindows(rows, now, metric, -1, pageCursor{}, nil)
}
func audienceWindows(rows []View, now time.Time, metric string, only int, cursor pageCursor, match map[string][]Rank) Summary {
	now = now.UTC()
	template, _ := report(nil, now, "requests")
	index := slices.Index(audienceMetrics, metric)
	for p := range template.Periods {
		if only >= 0 && only != p {
			continue
		}
		window := &template.Periods[p]
		times := window.Series[0].Points
		n := len(times)
		start := windowStart(now, window.ID)
		bins := make([]counts, n)
		type seen struct {
			last         time.Time
			first, pages int
		}
		sessions := map[string]seen{}
		type keyAndLabel struct{ key, label string }
		seenPages := map[keyAndLabel]int{}
		seenSources := map[keyAndLabel]bool{}
		ranks := map[string]observationBins{"sites": {}, "page-visitors": {}, "source-visitors": {}, "pages": {}, "sources": {}, "devices": {}, "browsers": {}, "systems": {}, "countries": {}}
		for _, v := range rows {
			at := v.At.UTC()
			if at.Before(start) || at.After(now) {
				continue
			}
			j := int(at.Sub(start) / (24 * time.Hour))
			if p == 0 {
				j = int(at.Sub(start) / time.Hour)
			}
			if p == 4 {
				j = (at.Year()-start.Year())*12 + int(at.Month()-start.Month())
			}
			key := v.site + "\x00" + at.Format(time.DateOnly) + v.Visitor
			if v.site != "" {
				if metric == "views" || metric == "visitors" && sessions[key].last.IsZero() || metric == "visits" && (sessions[key].last.IsZero() || at.Sub(sessions[key].last) > 30*time.Minute) {
					ranks["sites"].add(v.site, j)
				}
			} else if page := (keyAndLabel{key, v.Page}); seenPages[page] == 0 {
				seenPages[page] = j + 1 // one-based first interval
				ranks["page-visitors"].add(v.Page, j)
			}
			prev := sessions[key]
			if prev.last.IsZero() {
				bins[j].visitors++
				if v.Country != "" {
					ranks["countries"].add(v.Country, j)
				}
				ranks["devices"].add(v.Device, j)
				ranks["browsers"].add(v.Browser, j)
				ranks["systems"].add(v.OS, j)
			}
			if prev.last.IsZero() || at.Sub(prev.last) > 30*time.Minute {
				prev = seen{first: j}
				bins[j].visits++
				bins[j].bounces++
				ranks["sources"].add(v.Source, j)
				if source := (keyAndLabel{key, v.Source}); !seenSources[source] {
					seenSources[source] = true
					ranks["source-visitors"].add(v.Source, j)
				}
			} else if prev.pages == 1 {
				bins[prev.first].bounces--
			}
			prev.last = at
			prev.pages++
			sessions[key] = prev
			bins[j].views++
			if v.site == "" {
				ranks["pages"].add(v.Page, j)
			}
		}
		window.Ranks = map[string][]Rank{}
		for k, v := range ranks {
			if (k == "pages" || k == "page-visitors") && only < 0 {
				page := &Window{ID: window.ID}
				wanted := pageCursor{}
				if (k == "page-visitors") == cursor.visitors {
					wanted = cursor
				}
				window.Ranks[k] = rankPage(v, n, page, wanted)
				if k == "pages" {
					window.PageStart, window.PageTotal, window.NextPages = page.PageStart, page.PageTotal, page.NextPages
				} else if page.PageTotal > 0 {
					if page.PageStart == 0 {
						// The tail covers many paths. Count a daily visitor once,
						// in the first interval they opened any of those paths.
						list := window.Ranks[k]
						shown := make(map[string]bool, len(list)-1)
						for _, r := range list[:len(list)-1] {
							shown[r.Label] = true
						}
						first := map[string]int{}
						for page, interval := range seenPages {
							if !shown[page.label] && (first[page.key] == 0 || interval < first[page.key]) {
								first[page.key] = interval
							}
						}
						tail := &list[len(list)-1]
						tail.Count = len(first)
						clear(tail.Trend)
						for _, interval := range first {
							tail.Trend[interval-1]++
						}
					}
					if page.NextPages != "" {
						page.NextPages = "visitors." + page.NextPages
					}
					window.VisitorPages = &WindowPage{page.PageStart, page.PageTotal, page.NextPages}
				}
			} else if k == "pages" || k == "page-visitors" {
				// For the comparison, fetch exactly the labels visible now, even
				// if they were on a different page in the previous period.
				selected := observationBins{}
				for _, r := range match[k] {
					if obs := v[r.Label]; len(obs) > 0 {
						selected[r.Label] = obs
					}
				}
				window.Ranks[k] = rank(selected, n)
			} else {
				if k == "countries" && len(v) > 100 {
					// Keep country codes independent of the page cursor.
					list := rankPage(v, n, &Window{}, pageCursor{})
					list[len(list)-1].Label = "Other countries"
					window.Ranks[k] = list
				} else {
					window.Ranks[k] = rank(v, n)
				}
			}
		}
		window.Counters = nil
		series := Measurement{ID: metric, Label: labels[index]}
		if metric == "bounce" {
			series.Unit = "%"
		}
		var total counts
		for j, c := range bins {
			total.merge(c)
			vals := c.values()
			// Sparse hourly data may include only the continuation of a visit.
			if c.views != 0 && (index < 3 || c.visits > 0) {
				times[j].Value = &vals[index]
			}
		}
		series.Points = times
		window.Series = []Measurement{series}
		vals := total.values()
		for i, id := range audienceMetrics {
			t := Total{ID: id, Label: labels[i]}
			if len(vals) > 0 {
				t.Value = &vals[i]
			}
			if id == "bounce" {
				t.Unit = "%"
			}
			window.Counters = append(window.Counters, t)
		}
	}
	return template
}

// AudienceReport accepts chronologically ordered, scoped observations.
// Show prior results only with evidence on both sides of every interval.
func AudienceReport(rows []View, now time.Time, metric string) (Summary, error) {
	return audiencePage(rows, now, metric, "")
}

func observedIntervals(points []Bucket) int {
	observed := 0
	for _, p := range points {
		if p.Value != nil {
			observed++
		}
	}
	return observed
}

func audiencePage(rows []View, now time.Time, metric, after string) (Summary, error) {
	cursor, err := parseCursor(after)
	if err != nil {
		return Summary{}, err
	}
	if !AudienceMetric(metric) {
		return Summary{}, errors.New("unknown audience metric")
	}
	if !sort.SliceIsSorted(rows, func(i, j int) bool { return rows[i].At.Before(rows[j].At) }) {
		return Summary{}, errors.New("unsorted observations")
	}
	now = now.UTC()
	result := audienceWindows(rows, now, metric, -1, cursor, nil)
	for p, w := range result.Periods {
		end := windowStart(now, w.ID).Add(-time.Nanosecond)
		current := &result.Periods[p]
		points := current.Series[0].Points
		sample := Sampling{Unit: "day", Possible: len(points), PriorPossible: len(points), Observed: observedIntervals(points)}
		switch w.ID {
		case "day":
			sample.Unit = "hour"
		case "twelve-months":
			sample.Unit = "month"
		}
		if len(rows) == 0 || rows[0].At.After(end) {
			current.Sampling = &sample
			continue
		}
		prior := audienceWindows(rows, end, metric, p, pageCursor{}, current.Ranks).Periods[p]
		sample.Previous = observedIntervals(prior.Series[0].Points)
		if !sample.complete() {
			current.Sampling = &sample
		} else {
			current.previous(prior)
			for k := range current.Counters {
				current.Counters[k].Before = prior.Counters[k].Value
			}
			current.Series[0].Before = prior.Series[0].Points
			// Match by dimension and label. Rank positions move and an aggregate
			// tail can represent a completely different set of paths next time.
			for dim, list := range current.Ranks {
				previous := make(map[string][]int, len(prior.Ranks[dim]))
				for _, r := range prior.Ranks[dim] {
					if r.Label != "Other pages" && r.Label != "Other countries" {
						previous[r.Label] = r.Trend
					}
				}
				for i := range list {
					list[i].Before = previous[list[i].Label]
				}
			}
		}
	}
	return result, nil
}
func (s Store) ReadAudience(ctx context.Context, account, site, metric string) (map[string]any, error) {
	return s.ReadAudiencePage(ctx, account, site, metric, "")
}

func (s Store) ReadAudiencePage(ctx context.Context, account, site, metric, after string) (map[string]any, error) {
	if _, err := parseCursor(after); err != nil {
		return nil, err
	}
	return s.readViews(ctx, account, []string{site}, metric, after, false)
}

// ReadOverview uses only the server-authorized inventory page. Grouping
// keys include the website, even if two sites have the same daily digest.
func (s Store) ReadOverview(ctx context.Context, account string, sites []string, metric string) (map[string]any, error) {
	if len(sites) == 0 || len(sites) > 50 || (metric != "visitors" && metric != "visits" && metric != "views") {
		return nil, errors.New("invalid overview scope")
	}
	return s.readViews(ctx, account, sites, metric, "", true)
}
func (s Store) readViews(ctx context.Context, account string, sites []string, metric, after string, overview bool) (map[string]any, error) {
	now := time.Now().UTC()
	args := []any{account, comparisonStart(now), now}
	bind := make([]string, len(sites))
	for i, site := range sites {
		args = append(args, site)
		bind[i] = "$" + strconv.Itoa(len(args))
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT site_id,at,visitor,page,source,device,browser,os,country FROM deployables_audience WHERE account_id=$1 AND at >= $2 AND at <= $3 AND site_id IN (`+strings.Join(bind, ",")+`) ORDER BY at,event LIMIT 250001`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var views []View
	for rows.Next() {
		var v View
		if err = rows.Scan(&v.site, &v.At, &v.Visitor, &v.Page, &v.Source, &v.Device, &v.Browser, &v.OS, &v.Country); err != nil {
			return nil, err
		}
		if len(views) == 250000 {
			return nil, errors.New("audience exceeds read limit")
		}
		if !overview {
			v.site = ""
		}
		views = append(views, v)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(views) == 0 {
		return map[string]any{"coverage": "No consented page views available."}, nil
	}
	report, err := audiencePage(views, now, metric, after)
	if err != nil {
		return nil, err
	}
	if overview {
		for i := range report.Periods {
			w := &report.Periods[i]
			w.Counters = w.Counters[:3]
			for k := range w.Ranks {
				if k != "sites" && k != "source-visitors" && k != "countries" {
					delete(w.Ranks, k)
				}
			}
		}
		return map[string]any{"summary": report, "coverage": "Consented visits across the websites on this page. Each website counts daily visitors separately. Sources count visitors per source. Countries include only verified edge observations.", "updated": views[len(views)-1].At.UTC().Format(time.RFC3339)}, nil
	}
	return map[string]any{"summary": report, "updated": views[len(views)-1].At.UTC().Format(time.RFC3339), "coverage": "Consented page views only. Visitors count once per UTC day. A gap over 30 minutes starts a new visit. Blank periods have no observations. Countries include only verified edge observations."}, nil
}
