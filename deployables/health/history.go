package health

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"
)

// An imported day is neither a native Hour nor a set of consented Views.
// Keep the original histogram boundaries and daily visitor semantics.
type archiveDay struct {
	requests, errors, missing, bytes, bots int64
	hist                                   [64]int64
	known                                  bool
	visitors, visits, views, bounces       int64
}

func (d *archiveDay) add(b archiveDay) {
	d.requests += b.requests
	d.errors += b.errors
	d.missing += b.missing
	d.bytes += b.bytes
	d.bots += b.bots
	for i, n := range b.hist {
		d.hist[i] += n
	}
	if b.known {
		d.known = true
		d.visitors += b.visitors
		d.visits += b.visits
		d.views += b.views
		d.bounces += b.bounces
	}
}

// The edge stored four buckets per doubling from 0.5 ms. Merge counts
// first, then interpolate within the target bucket in logarithmic space.
func (d archiveDay) value(id string) *float64 {
	if AudienceMetric(id) && !d.known {
		return nil
	}
	var n float64
	switch id {
	case "requests":
		n = float64(d.requests)
	case "errors":
		n = float64(d.errors)
	case "missing":
		n = float64(d.missing)
	case "bots":
		n = float64(d.bots)
	case "bytes":
		n = float64(d.bytes)
	case "visitors":
		n = float64(d.visitors)
	case "visits":
		n = float64(d.visits)
	case "views":
		n = float64(d.views)
	case "depth", "bounce":
		if d.visits == 0 {
			return nil
		}
		n = math.Round(10*float64(d.views)/float64(d.visits)) / 10
		if id == "bounce" {
			n = math.Round(1000*float64(d.bounces)/float64(d.visits)) / 10
		}
	case "median", "p95":
		if d.requests == 0 {
			return nil
		}
		rank := .95 * float64(d.requests)
		if id == "median" {
			rank = .5 * float64(d.requests)
		}
		for i, count := range d.hist {
			if count > 0 && rank <= float64(count) {
				n = .5 * math.Exp2((float64(i)+rank/float64(count))/4)
				return &n
			}
			rank -= float64(count)
		}
		return nil
	default:
		return nil
	}
	return &n
}

func archiveReport(days map[time.Time]archiveDay, end time.Time, metric string) (Summary, error) {
	audience := AudienceMetric(metric)
	var tiles []Total
	if audience {
		for i, id := range audienceMetrics {
			t := Total{ID: id, Label: labels[i]}
			if id == "visitors" {
				t.Label = "Daily visitors (sum)"
			}
			if id == "bounce" {
				t.Unit = "%"
			}
			tiles = append(tiles, t)
			if id == metric {
				tiles[0], tiles[i] = tiles[i], tiles[0]
			}
		}
	} else {
		f, err := report(nil, end, metric)
		if err != nil {
			return Summary{}, err
		}
		tiles = f.Periods[0].Counters
		for i, t := range tiles {
			switch t.ID {
			case "median":
				tiles[i].Label = "Median (estimate)"
			case "p95":
				tiles[i].Label = "P95 (estimate)"
			}
		}
	}
	build := func(id string, n int, last time.Time) (Window, int) {
		first := last.AddDate(0, 0, 1-n)
		w := Window{ID: id, Start: first.Format(time.RFC3339), Through: last.Add(24*time.Hour - time.Second).Format(time.RFC3339)}
		w.Counters = append([]Total(nil), tiles...)
		for _, t := range tiles {
			if t.ID == metric || metric == "latency" && t.Unit == "ms" {
				w.Series = append(w.Series, Measurement{ID: t.ID, Label: t.Label, Unit: t.Unit})
			}
		}
		var sum archiveDay
		observed := 0
		for i := 0; i < n; i++ {
			at := first.AddDate(0, 0, i)
			d, ok := days[at]
			ok = ok && (!audience || d.known)
			if ok {
				sum.add(d)
				observed++
			}
			for j, m := range w.Series {
				p := Bucket{At: at.Format("02 Jan")}
				if ok {
					p.Value = d.value(m.ID)
				}
				w.Series[j].Points = append(m.Points, p)
			}
		}
		if observed > 0 {
			for j, c := range w.Counters {
				w.Counters[j].Value = sum.value(c.ID)
			}
		}
		return w, observed
	}
	var out Summary
	for _, p := range []struct {
		id string
		n  int
	}{{"week", 7}, {"month", 30}, {"quarter", 90}} {
		w, seen := build(p.id, p.n, end)
		prior, old := build(p.id, p.n, end.AddDate(0, 0, -p.n))
		if seen == p.n && old == p.n {
			for i, m := range w.Series {
				complete := true
				for j, b := range m.Points {
					if b.Value == nil || prior.Series[i].Points[j].Value == nil {
						complete = false
						break
					}
				}
				if complete {
					w.Series[i].Before = prior.Series[i].Points
					w.previous(prior)
				}
			}
			if w.PreviousStart != "" {
				for i, c := range w.Counters {
					if c.Value != nil {
						w.Counters[i].Before = prior.Counters[i].Value
					}
				}
			}
		}
		out.Periods = append(out.Periods, w)
	}
	return out, nil
}

// ReadHistory anchors every range to the last imported day. The latest
// pair of 90-day periods bounds the database read even after repeat imports.
func (s Store) ReadHistory(ctx context.Context, account, site, metric string) (map[string]any, error) {
	none := map[string]any{"coverage": "No historical measurements for this website."}
	var installed bool
	if err := s.DB.QueryRowContext(ctx, "SELECT to_regclass('deployables_history') IS NOT NULL").Scan(&installed); err != nil {
		return nil, err
	}
	if !installed {
		return none, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT day::timestamp AT TIME ZONE 'UTC',requests,errors,not_found,bytes,bot_requests,array_to_json(duration_hist),visitors,visits,page_views,bounces
 FROM deployables_history WHERE account_id=$1 AND site_id=$2 AND day<(now() AT TIME ZONE 'UTC')::date ORDER BY day DESC LIMIT 180`, account, site)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	days := map[time.Time]archiveDay{}
	var end time.Time
	var audience bool
	for rows.Next() {
		var d archiveDay
		var day time.Time
		var raw []byte
		var v, sessions, views, bounces sql.NullInt64
		if err = rows.Scan(&day, &d.requests, &d.errors, &d.missing, &d.bytes, &d.bots, &raw, &v, &sessions, &views, &bounces); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &d.hist); err != nil {
			return nil, err
		}
		remaining := d.requests
		for _, n := range d.hist {
			if n < 0 || n > remaining {
				return nil, errors.New("invalid duration counts")
			}
			remaining -= n
		}
		if remaining != 0 {
			return nil, errors.New("incomplete duration counts")
		}
		day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
		if end.IsZero() {
			end = day
		}
		d.known = v.Valid
		audience = audience || d.known
		d.visitors, d.visits, d.views, d.bounces = v.Int64, sessions.Int64, views.Int64, bounces.Int64
		days[day] = d
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if end.IsZero() || AudienceMetric(metric) && !audience {
		return none, nil
	}
	f, err := archiveReport(days, end, metric)
	if err != nil {
		return nil, err
	}
	coverage := "Legacy edge requests. Totals cover recorded days only. Response times are estimates."
	if AudienceMetric(metric) {
		coverage = "Legacy estimates, separate from opt-in counts. Daily visitors are summed across recorded days. No breakdowns."
	}
	return map[string]any{"coverage": coverage, "summary": f, "updated": end.Format("02 Jan 2006")}, nil
}
