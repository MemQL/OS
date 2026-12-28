package siteaccess

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/clientaddr"
	"github.com/MemQL/OS/deployables/shopper"
)

const cookieName = "__Host-MemQLAccess"

type Handler struct {
	Store  Store
	Host   string
	Limits *shopper.Limits
	Engine shopper.Executor
}

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Type", "application/json")
	s := h.Store
	if s.Policy == nil || s.DB == nil || r.Host != h.Host || r.URL.RawQuery != "" || r.URL.EscapedPath() != r.URL.Path || h.Limits == nil {
		w.WriteHeader(404)
		return
	}
	route := strings.TrimPrefix(r.URL.Path, "/_memql/access")
	ctx := r.Context()
	raw := ""
	if ck, err := r.Cookie(cookieName); err == nil {
		raw = ck.Value
	}
	result := func(value any) { _ = json.NewEncoder(w).Encode(value) }
	if r.Method == "GET" && route == "" {
		c, ok := s.session(ctx, h.Host, raw)
		result(map[string]any{"active": ok, "gate": c.Gate, "guest": c.Guest})
		return
	}
	if r.Method != "POST" || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "https://"+h.Host {
		w.WriteHeader(403)
		return
	}
	client, _ := clientaddr.FromRequest(r)
	if !h.Limits.AllowForm(s.Policy.Site, client, time.Now()) {
		w.WriteHeader(429)
		return
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		w.WriteHeader(415)
		return
	}
	body := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	body.DisallowUnknownFields()
	parse := func(out any) bool { return body.Decode(out) == nil && body.Decode(new(any)) == io.EOF }
	set := func(token string, until time.Time) {
		c := &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: true, Expires: until}
		if token == "" {
			c.MaxAge = -1
		}
		http.SetCookie(w, c)
	}
	switch route {
	case "/leave":
		if !parse(&struct{}{}) {
			w.WriteHeader(400)
			return
		}
		if _, err := s.DB.ExecContext(ctx, "DELETE FROM deployables_access_sessions WHERE scope=$1 AND host=$2 AND token_digest=$3", s.Policy.Scope, h.Host, Digest(raw)); err != nil {
			w.WriteHeader(503)
			return
		}
		set("", time.Time{})
		result(map[string]bool{"active": false})
	case "", "/guest":
		var in struct {
			Code string `json:"code"`
		}
		if route == "" && !parse(&in) || route != "" && !parse(&struct{}{}) {
			w.WriteHeader(400)
			return
		}
		token, exp, err := s.unlock(ctx, h.Host, in.Code, route != "")
		if err != nil {
			w.WriteHeader(403)
			return
		}
		set(token, exp)
		result(map[string]bool{"active": true})
	case "/call":
		var in struct {
			Call string         `json:"call"`
			Args map[string]any `json:"args"`
		}
		if !parse(&in) {
			w.WriteHeader(400)
			return
		}
		c, ok := s.session(ctx, h.Host, raw)
		if !ok || h.Engine == nil {
			w.WriteHeader(403)
			return
		}
		q, ok := s.Policy.statement(c, in.Call, in.Args)
		if !ok {
			w.WriteHeader(403)
			return
		}
		// Only server-only constructs explicitly in the installed gate may run.
		rows, err := h.run(ctx, q)
		if err != nil {
			w.WriteHeader(403)
			return
		}
		result(map[string]any{"rows": rows})
	default:
		w.WriteHeader(404)
	}
}

// run is what a reviewed statement answers. Nobody is signed in, so it runs as the
// site's own work, in the site's organization, whoever set the site up and wherever
// they are by now. The Engine holds such work to no organization, so whether this one
// is active is asked first.
func (h Handler) run(ctx context.Context, statement string) ([]map[string]any, error) {
	account := h.Store.Policy.Account
	ctx = auth.ContextWithSystemActor(auth.ContextWithInternalOrigin(ctx), "deployables:access")
	ctx = auth.ContextWithCallAccount(ctx, account)
	asks, err := parser.RenderCall("query clientAccountById", map[string]any{"accountId": account})
	if err != nil {
		return nil, err
	}
	reading, failures := auth.ContextWithReadFailures(memql.ContextWithFreshRead(ctx))
	found, err := h.Engine.Execute(reading, asks)
	if err = cmp.Or(err, failures.Err()); err != nil {
		return nil, err
	}
	if rows := memql.MaterializeRows(found.OutputPayload()); len(rows) != 1 || rows[0]["status"] != "active" {
		return nil, denied
	}
	answer, err := h.Engine.Execute(ctx, statement)
	if err != nil || answer == nil {
		return nil, cmp.Or(err, denied)
	}
	return memql.MaterializeRows(answer.OutputPayload()), nil
}
