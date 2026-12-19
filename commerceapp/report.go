// Package commerce reports a store's sales without exposing individual orders.
package commerce

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

var incomplete = errors.New("incomplete store data")

// Event is the provider-neutral monetary change on the day it occurred.
// Amounts are integer minor units. Reversal and discount are deductions.
type Event struct {
	At                                      time.Time
	Order                                   bool
	Total, Gross, Discount, Reversal, Units int64
	Product                                 string
}

type Dataset struct {
	Currency, Zone string
	Since, AsOf    time.Time
	Events         []Event
}
type Point struct {
	At    string `json:"at"`
	Value *int64 `json:"value"`
}
type Measure struct {
	ID     string  `json:"id"`
	Label  string  `json:"label"`
	Unit   string  `json:"unit"`
	Points []Point `json:"points"`
	Before []Point `json:"before,omitempty"`
}
type Counter struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Unit   string `json:"unit"`
	Value  *int64 `json:"value"`
	Before *int64 `json:"before,omitempty"`
}
type Rank struct {
	Label string `json:"label"`
	Value int64  `json:"value"`
	Unit  string `json:"unit"`
}
type Window struct {
	Interval      string            `json:"interval"`
	Start         string            `json:"start"`
	Through       string            `json:"through"`
	PreviousStart string            `json:"previousStart,omitempty"`
	PreviousEnd   string            `json:"previousEnd,omitempty"`
	Comparable    bool              `json:"comparable"`
	Complete      bool              `json:"complete"`
	Totals        []Counter         `json:"totals"`
	Measures      []Measure         `json:"measures"`
	Ranks         map[string][]Rank `json:"ranks"`
}

type numbers [8]int64

var fields = []struct{ id, label string }{
	{"total", "Total sales"}, {"net", "Net sales"}, {"gross", "Gross sales"}, {"discounts", "Discounts"},
	{"reversals", "Sales reversals"}, {"average", "Average order value"}, {"orders", "Orders"}, {"units", "Net units sold"},
}

func (n *numbers) add(e Event) error {
	d := numbers{e.Total, e.Gross - e.Discount - e.Reversal, e.Gross, e.Discount, e.Reversal, e.Gross - e.Discount, 0, e.Units}
	if e.Order {
		d[6] = 1
	}
	for i, v := range d {
		if v > maxSafe || v < -maxSafe || n[i]+v > maxSafe || n[i]+v < -maxSafe {
			return incomplete
		}
		n[i] += v
	}
	return nil
}

const maxSafe = 1<<53 - 1

func (n numbers) value(i int) *int64 {
	v := n[i]
	if i == 5 {
		if n[6] == 0 {
			return nil
		}
		// Round the period's ratio once, ties to even.
		q, r := v/n[6], v%n[6]
		if r*2 > n[6] || r*2 == n[6] && q%2 != 0 {
			q++
		}
		v = q
	}
	return &v
}
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

type span struct {
	start, end time.Time
	label      string
}

func periods(now time.Time, period string) ([]span, error) {
	y, m, d := now.Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	offset := func(i int) time.Time { return midnight.AddDate(0, 0, i) }
	var n int
	label := "02 Jan"
	switch period {
	case "day":
		n = 24
		label = "02 Jan 15:04 -0700"
		h := now.Add(-time.Duration(now.Minute())*time.Minute - time.Duration(now.Second())*time.Second - time.Duration(now.Nanosecond()))
		offset = func(i int) time.Time { return h.Add(time.Duration(i) * time.Hour) }
	case "week":
		n = 7
	case "month":
		n = 30
	case "quarter":
		n = 90
	case "twelve-months":
		n = 12
		label = "Jan 2006"
		offset = func(i int) time.Time { return time.Date(y, m+time.Month(i), 1, 0, 0, 0, 0, now.Location()) }
	default:
		return nil, errors.New("unknown period")
	}
	out := make([]span, 2*n)
	for i := range out {
		a := offset(i + 1 - 2*n)
		end := offset(i + 2 - 2*n)
		if i == 2*n-1 {
			end = now
		}
		if i == n-1 {
			end = a.Add(now.Sub(offset(0)))
			if period != "day" {
				day := a.Day()
				if period == "twelve-months" {
					day = now.Day()
				}
				end = time.Date(a.Year(), a.Month(), day, now.Hour(), now.Minute(), now.Second(), now.Nanosecond(), a.Location())
			}
			if end.After(offset(1 - n)) {
				end = offset(1 - n)
			}
		}
		out[i] = span{a, end, a.Format(label)}
	}
	return out, nil
}
func (d Dataset) Window(period string) (Window, error) {
	var w Window
	zone, err := time.LoadLocation(d.Zone)
	if err != nil || d.Zone == "" || d.Zone == "Local" || d.AsOf.IsZero() || d.Since.IsZero() || !d.AsOf.After(d.Since) {
		return w, incomplete
	}
	buckets, err := periods(d.AsOf.In(zone), period)
	if err != nil {
		return w, err
	}
	n := len(buckets) / 2
	w.Interval = period
	w.Start = stamp(buckets[n].start)
	w.Through = stamp(d.AsOf)
	w.Comparable = !d.Since.After(buckets[0].start)
	w.Complete = !d.Since.After(buckets[n].start)
	if w.Comparable {
		w.PreviousStart = stamp(buckets[0].start)
		w.PreviousEnd = stamp(buckets[n-1].end)
	}
	scale, err := decimals(d.Currency)
	if err != nil {
		return w, err
	}
	money := fmt.Sprintf("currency:%s:%d", d.Currency, scale)
	sums := make([]numbers, len(buckets))
	var totals [2]numbers
	products := map[string]numbers{}
	for _, e := range d.Events {
		j := sort.Search(len(buckets), func(i int) bool { return buckets[i].end.After(e.At) })
		if j == len(buckets) || e.At.Before(buckets[j].start) || e.At.Before(d.Since) {
			continue
		}
		if sums[j].add(e) != nil || totals[j/n].add(e) != nil {
			return Window{}, incomplete
		}
		if j >= n && e.Product != "" {
			v := products[e.Product]
			if v.add(e) != nil {
				return Window{}, incomplete
			}
			products[e.Product] = v
		}
	}
	for i, f := range fields {
		unit := money
		if i >= 6 {
			unit = ""
		}
		c := Counter{ID: f.id, Label: f.label, Unit: unit}
		if w.Complete {
			c.Value = totals[1].value(i)
		}
		if w.Comparable {
			c.Before = totals[0].value(i)
		}
		m := Measure{ID: f.id, Label: f.label, Unit: unit}
		for j, b := range buckets {
			p := Point{At: b.label}
			if !b.start.Before(d.Since) {
				p.Value = sums[j].value(i)
			}
			if j >= n {
				m.Points = append(m.Points, p)
			} else if w.Comparable {
				m.Before = append(m.Before, p)
			}
		}
		w.Totals = append(w.Totals, c)
		w.Measures = append(w.Measures, m)
	}
	w.Ranks = map[string][]Rank{}
	if w.Complete {
		for k, i := range map[string]int{"products": 1, "volume": 7} {
			unit := money
			if i == 7 {
				unit = ""
			}
			list := []Rank{}
			for title, v := range products {
				list = append(list, Rank{title, v[i], unit})
			}
			sort.Slice(list, func(i, j int) bool {
				if list[i].Value == list[j].Value {
					return list[i].Label < list[j].Label
				}
				return list[i].Value > list[j].Value
			})
			if len(list) > 100 {
				list = list[:100]
			}
			w.Ranks[k] = list
		}
	}
	return w, nil
}
