package commerce

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"time"
)

// A guest is an order without an assigned buyer. Multiple such orders cannot
// establish how many people bought something.
type Buyers struct {
	New        int `json:"new"`
	Returning  int `json:"returning"`
	Unassigned int `json:"unassigned"`
}

// Keep sparse aggregate buckets in the private snapshot, never order lines.
// The caller receives only the requested projection.
type Product struct {
	Label   string          `json:"label"`
	Buckets map[int]numbers `json:"buckets"`
}
type productSummary struct {
	Product
	last    time.Time
	current numbers
	active  bool
}
type analysis struct {
	first    map[string]time.Time
	seen     [2]map[string]bool
	guests   [2]int
	products map[string]*productSummary
}

func summarize(d Dataset) *analysis {
	a := &analysis{products: map[string]*productSummary{}}
	if d.References {
		a.first = map[string]time.Time{}
		a.seen = [2]map[string]bool{{}, {}}
		// Include earlier observations even when outside both displayed periods.
		for _, e := range d.Events {
			if !e.Order || e.Buyer == "" || e.At.Before(d.Since) || !e.At.Before(d.AsOf) {
				continue
			}
			if t, ok := a.first[e.Buyer]; !ok || e.At.Before(t) {
				a.first[e.Buyer] = e.At
			}
		}
	}
	return a
}
func (a *analysis) add(e Event, j, n int) error {
	if a.first != nil && e.Order {
		if e.Buyer == "" {
			a.guests[j/n]++
		} else {
			a.seen[j/n][e.Buyer] = true
		}
	}
	if e.Product == "" {
		return nil
	}
	key := e.productKey()
	p := a.products[key]
	if p == nil {
		p = &productSummary{Product: Product{Buckets: map[int]numbers{}}}
		a.products[key] = p
	}
	if e.At.After(p.last) || e.At.Equal(p.last) && e.Product < p.Label {
		p.Label = e.Product
		p.last = e.At
	}
	b := p.Buckets[j]
	if b.add(e) != nil {
		return incomplete
	}
	p.Buckets[j] = b
	if j >= n {
		p.active = true
		return p.current.add(e)
	}
	return nil
}
func (e Event) productKey() string {
	raw := "title:" + e.Product
	if e.ProductID != "" {
		raw = "product:" + e.ProductID
	}
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:16])
}
func (a *analysis) classify(index int, start time.Time) *Buyers {
	b := &Buyers{Unassigned: a.guests[index]}
	for ref := range a.seen[index] {
		if a.first[ref].Before(start) {
			b.Returning++
		} else {
			b.New++
		}
	}
	return b
}
func (a *analysis) finish(w *Window, d Dataset, buckets []span, money string) {
	n := len(buckets) / 2
	if a.first != nil {
		w.BuyerSince = stamp(d.Since)
		w.Buyers = a.classify(1, buckets[n].start)
		if w.Comparable {
			w.PreviousBuyers = a.classify(0, buckets[0].start)
		}
	}
	labels := map[string]int{}
	for _, p := range a.products {
		if p.active {
			labels[p.Label]++
		}
	}
	w.Products = map[string]Product{}
	w.Ranks = map[string][]Rank{}
	lists := w.Ranks
	if !w.Complete {
		w.Recorded = map[string][]Rank{}
		lists = w.Recorded
	}
	for k, i := range map[string]int{"products": 1, "volume": 7} {
		unit := money
		if i == 7 {
			unit = ""
		}
		list := []Rank{}
		for id, p := range a.products {
			if !p.active {
				continue
			}
			label := p.Label
			if labels[label] > 1 {
				label += " · " + id[:8]
			}
			list = append(list, Rank{Label: label, Value: p.current[i], Unit: unit, Key: id})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].Value != list[j].Value {
				return list[i].Value > list[j].Value
			}
			if list[i].Label != list[j].Label {
				return list[i].Label < list[j].Label
			}
			return list[i].Key < list[j].Key
		})
		if len(list) > 100 {
			list = list[:100]
		}
		for _, r := range list {
			p := a.products[r.Key].Product
			p.Label = r.Label
			w.Products[r.Key] = p
		}
		lists[k] = list
	}
}

// Select redacts the lookup map even for the store view. Use only a product
// ranked in this authorized snapshot, period and placement.
func (w Window) Select(key string) (Window, error) {
	p, ok := w.Products[key]
	w.Products = nil
	if key == "" {
		return w, nil
	}
	if !ok || len(w.Measures) != len(fields) || len(w.Totals) != len(fields) {
		return Window{}, incomplete
	}
	w.Product = p.Label
	w.Ranks = nil
	w.Recorded = nil
	w.Buyers = nil
	w.PreviousBuyers = nil
	w.BuyerSince = ""
	n := len(w.Measures[0].Points)
	var totals [2]numbers
	for j, row := range p.Buckets {
		if j < 0 || j >= 2*n {
			return Window{}, incomplete
		}
		for i, x := range row {
			if x > maxSafe || x < -maxSafe {
				return Window{}, incomplete
			}
			totals[j/n][i] += x
			if v := totals[j/n][i]; v > maxSafe || v < -maxSafe {
				return Window{}, incomplete
			}
		}
	}
	all := w.Measures
	w.Totals = nil
	w.Measures = nil
	for _, i := range []int{1, 2, 3, 4, 7} {
		m := all[i]
		c := Counter{ID: m.ID, Label: m.Label, Unit: m.Unit}
		if w.Complete {
			c.Value = totals[1].value(i)
		}
		if w.Comparable {
			c.Before = totals[0].value(i)
		}
		points := func(src []Point, offset int) []Point {
			out := append([]Point(nil), src...)
			for j, v := range out {
				if v.Value != nil {
					out[j].Value = p.Buckets[j+offset].value(i)
				}
			}
			return out
		}
		m.Points = points(m.Points, n)
		m.Before = points(m.Before, 0)
		w.Measures = append(w.Measures, m)
		w.Totals = append(w.Totals, c)
	}
	return w, nil
}
