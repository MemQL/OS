package deployables

import (
	"sort"
	"time"

	"github.com/MemQL/Engine/component/memql"
)

type publication struct{ site, ref string }

func rowTime(row map[string]any, field string) time.Time {
	if t, ok := row[field].(time.Time); ok {
		return t
	}
	t, _ := time.Parse(time.RFC3339Nano, siteText(row, field))
	return t
}

// A run is live when every site it published serves its reference or a later
// run's reference. A site removed from this package no longer participates.
func deployedVersion(pkg map[string]any, runs, sites []map[string]any) (string, bool, bool) {
	ordered := append([]map[string]any(nil), runs...)
	started := func(r map[string]any) time.Time {
		t := rowTime(r, "startedAt")
		if t.IsZero() {
			return rowTime(r, "createdAt")
		}
		return t
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := started(ordered[i]), started(ordered[j])
		if a.Equal(b) {
			return siteText(ordered[i], "id") > siteText(ordered[j], "id")
		}
		return a.After(b)
	})
	serving := map[string]string{}
	for _, s := range sites {
		serving[memql.BareShortId(siteText(s, "id"))] = siteText(s, "bundleRef")
	}
	latest := map[publication]int{}
	pubs := make([][]publication, len(ordered))
	for i, r := range ordered {
		if siteText(r, "status") == "publishing" {
			return "", false, false
		}
		var outcomes []map[string]any
		switch v := r["deployables"].(type) {
		case []map[string]any:
			outcomes = v
		case []any:
			for _, o := range v {
				if m, ok := o.(map[string]any); ok {
					outcomes = append(outcomes, m)
				}
			}
		}
		for _, o := range outcomes {
			ref := siteText(o, "candidateRef")
			if ref == "" {
				ref = siteText(o, "bundleRef")
			}
			p := publication{memql.BareShortId(siteText(o, "siteId")), ref}
			if p.site == "" || p.ref == "" {
				continue
			}
			pubs[i] = append(pubs[i], p)
			if _, seen := latest[p]; !seen {
				latest[p] = i
			}
		}
	}
	for i, r := range ordered {
		if siteText(r, "status") != "succeeded" {
			continue
		}
		live := true
		for _, p := range pubs[i] {
			now, exists := serving[p.site]
			if !exists || now == p.ref {
				continue
			}
			if n, ok := latest[publication{p.site, now}]; !ok || n >= i {
				live = false
				break
			}
		}
		if live {
			v := siteText(r, "sourceVersion")
			known := siteText(pkg, "latestKnownVersion")
			return v, known != "" && known != v, v != ""
		}
	}
	return "", false, false
}
