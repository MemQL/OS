package fleet

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"github.com/MemQL/OS/fleet/queue"
	"strings"
	"time"
)

func digest(text string) string { h := sha256.Sum256([]byte(text)); return hex.EncodeToString(h[:]) }
func token(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
func (s *session) invite(ctx context.Context, a queue.Actor) (string, error) {
	// One live invitation per person. A short lookup bucket lets a mistyped
	// suffix count against this code without keeping a cleartext prefix.
	if _, err := s.tx.ExecContext(ctx, "DELETE FROM fleet_invite WHERE account=$1 AND person=$2", a.Account, a.Person); err != nil {
		return "", unavailable
	}
	for range 8 {
		var raw [5]byte
		rand.Read(raw[:])
		code := base32.StdEncoding.EncodeToString(raw[:])
		r, err := s.tx.ExecContext(ctx, `INSERT INTO fleet_invite(lookup,digest,account,person,expires) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, digest(code[:3]), digest(code), a.Account, a.Person, s.now.Add(10*time.Minute))
		if err != nil {
			return "", unavailable
		}
		if n, _ := r.RowsAffected(); n == 1 {
			return code, nil
		}
	}
	return "", unavailable
}

type hardware struct {
	Chip    string `json:"chip"`
	Memory  int    `json:"memory"`
	System  string `json:"system"`
	Version string `json:"version"`
}

// device is what is kept of a machine from when it was added. The day is
// Fleet's own, and missing for a machine from before it was kept.
type device struct {
	hardware
	Added time.Time `json:"added,omitzero"`
}
type pairing struct {
	hardware
	Name string `json:"name"`
	Code string `json:"code"`
}

// attempt counts one more request of a source that has not signed in, and says
// whether it is within what a source may send in a minute. An address is the
// transport peer, never a caller-controlled forwarding header.
func (p *provider) attempt(ctx context.Context, source string, limit int) (within bool, err error) {
	var n int
	now := p.now().UTC()
	if err := p.db.QueryRowContext(ctx, `INSERT INTO fleet_throttle(source_hash,expires,strikes) VALUES($1,$2,1)
 ON CONFLICT(source_hash) DO UPDATE SET strikes=CASE WHEN fleet_throttle.expires<=$3 THEN 1 ELSE fleet_throttle.strikes+1 END,
 expires=CASE WHEN fleet_throttle.expires<=$3 THEN $2 ELSE fleet_throttle.expires END RETURNING strikes`, digest(source), now.Add(time.Minute), now).Scan(&n); err != nil {
		return false, unavailable
	}
	return n <= limit, nil
}

func (p *provider) pair(ctx context.Context, ip string, r pairing) (any, error) {
	code := strings.ToUpper(r.Code)
	if len(code) != 8 || len(r.Name) > 120 || r.Name == "" || r.Memory < 0 || len(r.Chip) > 100 || len(r.System) > 100 || r.Version == "" || len(r.Version) > 80 || p.db == nil {
		return nil, denied
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	// Count attempts even when no invitation exists.
	if within, err := p.attempt(ctx, ip, 10); err != nil || !within {
		return nil, cmp.Or(err, denied)
	}
	lookup := digest(code[:3])
	var account string
	if err := found(p.db.QueryRowContext(ctx, "SELECT account FROM fleet_invite WHERE lookup=$1", lookup).Scan(&account)); err != nil {
		return nil, err
	}
	var result any
	err := p.with(ctx, account, func(s *session) error {
		var stored, person string
		err := found(s.tx.QueryRowContext(ctx, `SELECT digest,person FROM fleet_invite WHERE lookup=$1 AND account=$2 AND expires>$3 AND failures<5 FOR UPDATE`, lookup, account, s.now).Scan(&stored, &person))
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(digest(code)), []byte(stored)) != 1 {
			// Commit the failed try, even though the HTTP result is a refusal.
			_, err = s.tx.ExecContext(ctx, "UPDATE fleet_invite SET failures=failures+1 WHERE lookup=$1", lookup)
			return err
		}
		id, key, err := s.add(ctx, person, r.Name, r.hardware)
		if err != nil {
			return err
		}
		if _, err = s.tx.ExecContext(ctx, "DELETE FROM fleet_invite WHERE lookup=$1", lookup); err != nil {
			return unavailable
		}
		result = map[string]any{"id": id, "key": key}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, denied
	}
	return result, nil
}

// add puts a machine into the person's fleet in this account, if their role may
// have one now, and returns its id and the key of its own.
func (s *session) add(ctx context.Context, person, name string, h hardware) (id, key string, err error) {
	agent := queue.Agent{Account: s.account, ID: token(18)}
	if !s.q.PairNamed(queue.Actor{Account: s.account, Person: person}, agent, name) {
		return "", "", denied
	}
	key = "flm_" + token(32)
	info, _ := json.Marshal(device{h, s.now})
	if _, err := s.tx.ExecContext(ctx, "INSERT INTO fleet_device(account,id,digest,hardware) VALUES($1,$2,$3,$4)", s.account, agent.ID, digest(key), string(info)); err != nil {
		return "", "", unavailable
	}
	return agent.ID, key, nil
}
