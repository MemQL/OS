package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/MemQL/Engine/core/clientaddr"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/queue"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"
)

type advertisement struct {
	Version string        `json:"version"`
	State   string        `json:"state"`
	Models  []queue.Offer `json:"models"`
	Wait    *int          `json:"wait"`
}
type answer struct {
	Attempt int             `json:"attempt"`
	JSON    json.RawMessage `json:"json"`
	Failure queue.Refusal   `json:"failure"`
	queue.Usage
}
type heartbeat struct {
	Attempt  int `json:"attempt"`
	Progress int `json:"progress"`
}

func requestBody(b []byte, out any) bool {
	if !utf8.Valid(b) || contract.UniqueJSON(b) != nil || len(b) == 0 || b[0] != '{' {
		return false
	}
	// Go's default field matching is case-insensitive. Keep the wire
	// vocabulary exact even when the same name appears in two spellings.
	var fields map[string]json.RawMessage
	if json.Unmarshal(b, &fields) != nil {
		return false
	}
	for name := range fields {
		switch name {
		case "attempt", "progress", "json", "failure", "tokensIn", "tokensOut", "seconds", "model", "version", "state", "models", "wait", "code", "chip", "memory", "system", "name", "proof", "request", "secret", "asked":
		default:
			return false
		}
	}
	if models := fields["models"]; models != nil {
		var offers []map[string]json.RawMessage
		if json.Unmarshal(models, &offers) != nil {
			return false
		}
		for _, offer := range offers {
			for k := range offer {
				if strings.ToLower(k) != k {
					return false
				}
			}
		}
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(out) == nil
}

// visitor is who sent a request, for a limit that is each visitor's own: the
// address that the ingress saw. An IPv6 visitor has a whole network of addresses,
// and is that network. All whose address nobody knows are one visitor.
func visitor(r *http.Request) string {
	from, ok := clientaddr.FromRequest(r)
	if !ok {
		return ""
	}
	if from = from.Unmap(); from.Is6() {
		return netip.PrefixFrom(from, 64).Masked().String()
	}
	return from.String()
}

func (p *provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/json")
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.Method != "POST" || r.URL.RawQuery != "" || r.URL.RawPath != "" || media != "application/json" || r.Header.Get("Origin") != "" || r.Header.Get("Content-Encoding") != "" {
		w.WriteHeader(400)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(5 * time.Second))
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		w.WriteHeader(413)
		return
	}
	b = bytes.TrimSpace(b)
	path := strings.TrimPrefix(r.URL.Path, "/fleet/v1/")
	var result any
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if appEnded() && (path == "pair" || path == "join" || path == "joined" || strings.HasPrefix(path, "workstation/")) {
		w.WriteHeader(501) // the program says that no machine can be added here
		return
	}
	switch path {
	case "workstation/check", "workstation/begin", "workstation/continuation", "workstation/request", "workstation/claim", "workstation/context", "workstation/backup", "workstation/progress":
		result, err = p.workstationHTTP(r, path, b)
	case "pair":
		// A code can be guessed. So all who come one way share this limit, whatever
		// a proxy says of them.
		var v pairing
		if ip == "" || !requestBody(b, &v) {
			w.WriteHeader(400)
			return
		}
		result, err = p.pair(r.Context(), ip, v)
	case "join":
		var v joinAsk
		if !requestBody(b, &v) || !v.valid() {
			w.WriteHeader(400)
			return
		}
		result, err = p.join(r.Context(), visitor(r), v)
	case "joined":
		var v joinClaim
		if !requestBody(b, &v) || !v.valid() {
			w.WriteHeader(400)
			return
		}
		result, err = p.joined(r.Context(), visitor(r), v)
	default:
		if path == "work" {
			_ = rc.SetWriteDeadline(time.Now().Add(33 * time.Second))
		}
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if len(r.Header.Values("Authorization")) != 1 || !ok || !strings.HasPrefix(key, "flm_") || len(key) != 47 {
			w.WriteHeader(401)
			return
		}
		result, err = p.machine(r.Context(), digest(key), path, b)
	}
	if err != nil {
		switch {
		case errors.Is(err, denied):
			w.WriteHeader(401)
		case errors.Is(err, conflict):
			w.WriteHeader(409)
		case errors.Is(err, busy):
			w.WriteHeader(429)
		case errors.Is(err, notHere):
			w.WriteHeader(501)
		default:
			w.WriteHeader(503)
		}
		return
	}
	_ = json.NewEncoder(w).Encode(result)
}

var conflict = errors.New("work no longer available")

func (p *provider) machine(ctx context.Context, hash, path string, b []byte) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 31*time.Second)
	defer cancel()
	var id queue.Agent
	var generation int64
	if p.db == nil {
		return nil, denied
	}
	if err := found(p.db.QueryRowContext(ctx, `SELECT account,id,generation FROM fleet_device WHERE digest=$1`, hash).Scan(&id.Account, &id.ID, &generation)); err != nil {
		return nil, err
	}
	var result any
	var incoming advertisement
	var until time.Time
	var first = true
	parts := strings.Split(path, "/")
	for {
		signal := p.events.wait()
		err := p.with(ctx, id.Account, func(s *session) error {
			var good bool
			if err := s.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM fleet_device WHERE account=$1 AND id=$2 AND digest=$3 AND generation=$4)`, id.Account, id.ID, hash, generation).Scan(&good); err != nil {
				return unavailable
			}
			if !good || !s.q.Enabled(id) {
				return denied
			}
			switch {
			case path == "work":
				settings := s.q.Settings(id.Account)
				if first {
					if !requestBody(b, &incoming) || incoming.Version == "" || len(incoming.Version) > 80 || incoming.State != "ready" || incoming.Models == nil {
						return denied
					}
					wait := settings.PollSeconds
					if incoming.Wait != nil {
						wait = *incoming.Wait
						if wait < 0 || wait > settings.PollSeconds {
							return denied
						}
					}
					until = time.Now().Add(time.Duration(wait) * time.Second)
					if !s.q.Offer(id, "", incoming.Models) {
						return denied
					}
					first = false
				}
				if job, ok := s.q.Take(id); ok {
					result = map[string]any{"ticket": job.Ticket, "attempt": job.Attempt, "model": job.Model, "messages": job.Messages, "schema": job.Schema, "deadline": job.Deadline, "maxAnswerBytes": contract.MaxAnswerBytes, "heartbeat": settings.Heartbeat}
				}
			case path == "bye":
				if !requestBody(b, &struct{}{}) || !s.q.Bye(id) {
					return denied
				}
				if _, e := s.tx.ExecContext(ctx, `UPDATE fleet_device SET generation=generation+1 WHERE account=$1 AND id=$2`, id.Account, id.ID); e != nil {
					return unavailable
				}
				s.notify = true
				result = map[string]bool{"ok": true}
			case len(parts) == 3 && parts[0] == "calls" && parts[2] == "alive":
				var v heartbeat
				if !requestBody(b, &v) || v.Progress < 0 || !s.q.Alive(id, parts[1], v.Attempt) {
					return conflict
				}
				result = map[string]bool{"continue": true}
			case len(parts) == 3 && parts[0] == "calls" && parts[2] == "answer":
				var v answer
				if !requestBody(b, &v) || !s.q.AnswerWith(id, parts[1], v.Attempt, v.JSON, v.Failure, v.Usage) {
					return conflict
				}
				result = map[string]bool{"accepted": true}
				s.notify = true
			default:
				return denied
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if result != nil {
			return result, nil
		}
		remaining := time.Until(until)
		if remaining <= 0 {
			return map[string]bool{"nothing": true}, nil
		}
		// The timer also covers a missed notification or an owner's head start.
		timer := time.NewTimer(min(remaining, 2*time.Second))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-signal:
			timer.Stop()
		case <-timer.C:
		}
	}
}
