package health

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"time"

	"github.com/MemQL/OS/internal/nodedb"
)

// Independent writers never overwrite each other. Retrying after an unknown
// commit result is safe, including after a later snapshot has landed.
type Store struct {
	countryPeers []netip.Prefix
	DB           nodedb.DB
	Writer       string
}

func (s Store) Save(ctx context.Context, k Key, h Hour) error {
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO deployables_request_health
 (account_id,site_id,bucket,writer,requests,snapshot) VALUES ($1,$2,$3,$4,$5,$6::jsonb)
 ON CONFLICT (account_id,site_id,bucket,writer) DO UPDATE
 SET requests=EXCLUDED.requests,snapshot=EXCLUDED.snapshot
 WHERE deployables_request_health.requests<EXCLUDED.requests`, k.Account, k.Site, k.At, s.Writer, h.Requests, string(b))
	return err
}

func (s Store) Read(ctx context.Context, account, site, metric string) (map[string]any, error) {
	now := time.Now().UTC()
	rows, err := s.DB.QueryContext(ctx, `SELECT bucket,snapshot,writer FROM deployables_request_health
 WHERE account_id=$1 AND site_id=$2 AND bucket >= $3 AND bucket <= $4 ORDER BY bucket LIMIT 100001`, account, site, comparisonStart(now), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var latest time.Time
	hours := map[time.Time]Hour{}
	n := 0
	imported := map[time.Time]bool{}
	for rows.Next() {
		n++
		if n > 100000 {
			return nil, errors.New("too many health snapshots")
		}
		var at time.Time
		var raw []byte
		var h Hour
		var writer string
		if err = rows.Scan(&at, &raw, &writer); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &h); err != nil {
			return nil, err
		}
		at = at.UTC()
		if writer == "ingress-v1" {
			imported[at] = true
			hours[at] = Hour{}
		} else if imported[at] {
			continue
		}
		b := hours[at]
		b.Merge(h)
		hours[at] = b
		if h.Updated.After(latest) {
			latest = h.Updated
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if latest.IsZero() {
		return map[string]any{"coverage": "No recorded public requests."}, nil
	}
	f, err := Report(hours, now, metric)
	if err != nil {
		return nil, err
	}
	coverage := "Observed public requests only. Missing intervals are blank."
	if now.Sub(latest) > time.Hour {
		coverage = "Last request over an hour ago. Collection may be delayed."
	}
	if metric == "bots" {
		coverage += " Based on declared user agents. Intervals and totals containing unclassified traffic are blank."
	}
	return map[string]any{"coverage": coverage, "summary": f, "updated": latest.Format(time.RFC3339)}, nil
}
