package siteaccess

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"time"
)

type Store struct {
	DB     *sql.DB
	Policy *Policy
}
type Code struct {
	ID, Gate, Label, Subject, Hint, Hash string
	Guest                                bool
	LastUsed                             time.Time `json:"-"`
	Expires                              time.Time
}
type State struct {
	Revision int64
	Codes    []Code
}
type Change struct {
	Action, ID, Gate, Label, Subject, Digest string
	Minutes                                  int
}

var (
	hex64   = regexp.MustCompile("^[0-9a-f]{64}$")
	label   = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9 ._()-]{0,59}$")
	subject = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$")
)

func Digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func random(n int) string { b := make([]byte, n); rand.Read(b); return hex.EncodeToString(b) }
func (s *State) edit(in Change, now time.Time) (Code, error) {
	if in.Action == "issueAccess" || in.Action == "accessExpiry" || in.Action == "issueGuest" {
		if in.Minutes < 1 || in.Minutes > 366*1440 {
			return Code{}, denied
		}
	} else if in.Minutes != 0 {
		return Code{}, denied
	}
	if in.Action == "issueAccess" || in.Action == "rotateAccess" {
		if !hex64.MatchString(in.Digest) {
			return Code{}, denied
		}
		for _, old := range s.Codes {
			if old.Hash == in.Digest {
				return Code{}, denied
			}
		}
	} else if in.Digest != "" {
		return Code{}, denied
	}
	if in.Action != "issueAccess" && (in.Label != "" || in.Subject != "") {
		return Code{}, denied
	}
	expires := now.Add(time.Duration(in.Minutes) * time.Minute)
	if in.Action == "issueAccess" || in.Action == "issueGuest" {
		if in.ID != "" || !gateName.MatchString(in.Gate) {
			return Code{}, denied
		}
		c := Code{Gate: in.Gate, ID: random(16), Guest: in.Action == "issueGuest", Expires: expires}
		if c.Guest {
			for _, old := range s.Codes {
				if old.Guest && old.Expires.After(now) {
					return Code{}, denied
				}
			}
			c.Label = "Guest pass"
		} else {
			if !label.MatchString(in.Label) || in.Label[len(in.Label)-1] == ' ' || in.Subject != "" && !subject.MatchString(in.Subject) {
				return Code{}, denied
			}
			c.Label, c.Subject, c.Hash, c.Hint = in.Label, in.Subject, in.Digest, in.Digest[:8]
		}
		if len(s.Codes) >= 100 {
			return Code{}, denied
		}
		s.Codes = append(s.Codes, c)
		return c, nil
	}
	if in.Gate != "" || in.ID == "" {
		return Code{}, denied
	}
	for i, c := range s.Codes {
		if c.ID != in.ID {
			continue
		}
		switch in.Action {
		case "revokeAccess":
			s.Codes = slices.Delete(s.Codes, i, i+1)
			return c, nil
		case "accessExpiry":
			if c.Guest {
				for _, old := range s.Codes {
					if old.ID != c.ID && old.Guest && old.Expires.After(now) {
						return Code{}, denied
					}
				}
			}
			c.Expires = expires
		case "rotateAccess":
			if c.Guest || !c.Expires.After(now) {
				return Code{}, denied
			}
			c.Hash, c.Hint = in.Digest, in.Digest[:8]
		default:
			return Code{}, denied
		}
		s.Codes[i] = c
		return c, nil
	}
	return Code{}, denied
}

func read(row *sql.Row) (State, error) {
	var s State
	var data, uses []byte
	err := row.Scan(&s.Revision, &data, &uses)
	if err == nil {
		err = json.Unmarshal(data, &s.Codes)
	}
	var last map[string]time.Time
	if err == nil {
		err = json.Unmarshal(uses, &last)
	}
	for i, c := range s.Codes {
		s.Codes[i].LastUsed = last[c.ID]
	}
	return s, err
}

const selectState = "SELECT revision,codes,last_use FROM deployables_site_access WHERE scope=$1"

func (s Store) List(ctx context.Context) (State, error) {
	if s.DB == nil || s.Policy == nil {
		return State{}, denied
	}
	state, err := read(s.DB.QueryRowContext(ctx, selectState, s.Policy.Scope))
	if errors.Is(err, sql.ErrNoRows) {
		return State{}, nil
	}
	// The operator has no need for even a pass digest.
	for i := range state.Codes {
		state.Codes[i].Hash = ""
	}
	return state, err
}
func (s Store) Edit(ctx context.Context, operator string, revision int64, in Change, check func(context.Context) error) error {
	if s.DB == nil || s.Policy == nil || operator == "" || check == nil || in.Gate != "" && !slices.Contains(s.Policy.Gates, in.Gate) {
		return denied
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	scope := s.Policy.Scope
	if _, err = tx.ExecContext(ctx, "INSERT INTO deployables_site_access(scope) VALUES ($1) ON CONFLICT DO NOTHING", scope); err != nil {
		return err
	}
	state, err := read(tx.QueryRowContext(ctx, selectState+" FOR UPDATE", scope))
	if err != nil {
		return err
	}
	if state.Revision != revision {
		return denied
	}
	if err := check(ctx); err != nil {
		return err
	}
	code, err := state.edit(in, time.Now().UTC())
	if err != nil {
		return denied
	}
	data, err := json.Marshal(state.Codes)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE deployables_site_access SET codes=$1,revision=revision+1,last_use=CASE WHEN $3 THEN last_use - $4::text ELSE last_use END WHERE scope=$2", string(data), scope, in.Action == "revokeAccess", code.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM deployables_access_sessions WHERE scope=$1 AND (code_id=$2 OR expires<=now())", scope, code.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO deployables_access_events(scope,revision,operator_id,code_id,action) VALUES ($1,$2,$3,$4,$5)", scope, revision+1, operator, code.ID, in.Action); err != nil {
		return err
	}
	return tx.Commit()
}

func (s Store) unlock(ctx context.Context, host, raw string, guest bool) (string, time.Time, error) {
	if !guest && !hex64.MatchString(raw) {
		return "", time.Time{}, denied
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", time.Time{}, denied
	}
	defer tx.Rollback()
	scope := s.Policy.Scope
	state, err := read(tx.QueryRowContext(ctx, selectState+" FOR UPDATE", scope))
	if err != nil {
		return "", time.Time{}, denied
	}
	now := time.Now().UTC()
	hash := Digest(raw)
	for _, c := range state.Codes {
		if c.Guest != guest || !c.Expires.After(now) || !guest && subtle.ConstantTimeCompare([]byte(c.Hash), []byte(hash)) != 1 {
			continue
		}
		token := random(32)
		exp := now.Add(24 * time.Hour)
		if c.Expires.Before(exp) {
			exp = c.Expires
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM deployables_access_sessions WHERE scope=$1 AND expires<=now()", scope); err != nil {
			return "", time.Time{}, denied
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO deployables_access_sessions(scope,token_digest,host,code_id,expires) VALUES ($1,$2,$3,$4,$5)", scope, Digest(token), host, c.ID, exp); err != nil {
			return "", time.Time{}, denied
		}
		if _, err = tx.ExecContext(ctx, "UPDATE deployables_site_access SET last_use=jsonb_set(last_use,ARRAY[$1::text],to_jsonb(clock_timestamp())) WHERE scope=$2", c.ID, scope); err != nil {
			return "", time.Time{}, denied
		}
		return token, exp, tx.Commit()
	}
	return "", time.Time{}, denied
}
func (s Store) session(ctx context.Context, host, raw string) (Code, bool) {
	if !hex64.MatchString(raw) {
		return Code{}, false
	}
	var id string
	var data []byte
	if s.DB.QueryRowContext(ctx, "SELECT code_id,codes FROM deployables_access_sessions JOIN deployables_site_access USING(scope) WHERE scope=$1 AND host=$2 AND token_digest=$3 AND expires>clock_timestamp()", s.Policy.Scope, host, Digest(raw)).Scan(&id, &data) != nil {
		return Code{}, false
	}
	var codes []Code
	if json.Unmarshal(data, &codes) != nil {
		return Code{}, false
	}
	for _, c := range codes {
		if c.ID == id && c.Expires.After(time.Now()) && slices.Contains(s.Policy.Gates, c.Gate) {
			return c, true
		}
	}
	return Code{}, false
}
