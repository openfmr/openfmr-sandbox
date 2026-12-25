package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Limits keep one visitor, or many, from filling the disk or using all of the server.
type Limits struct {
	Lifetime time.Duration // of a space
	Spaces   int           // at the same time
	Requests int           // in one space
	Saves    int           // creates, updates and deletes in one space
	Body     int64         // bytes in one request
	Every    time.Duration // time to earn one more new space, for all visitors together
	Burst    int           // new spaces that can be made at once
}

// Defaults are the limits of the public sandbox.
var Defaults = Limits{Lifetime: 24 * time.Hour, Spaces: 100, Requests: 3000, Saves: 300, Body: 64 << 10, Every: 10 * time.Second, Burst: 10}

//go:embed page sample.json
var files embed.FS

// Sandbox makes and removes spaces.
type Sandbox struct {
	databaseURL, publicURL string // the first is for the role openfmr_owner
	server                 *url.URL
	proxy                  http.Handler // passes a request on to OpenFMR
	limits                 Limits
	log                    *slog.Logger
	login                  *login

	mu     sync.Mutex
	spaces map[string]*space // by tenant slug
	tokens float64           // new spaces that may be made now
	filled time.Time         // when tokens was last raised
}

type space struct {
	ends            time.Time
	requests, saves int
}

// New prepares the database. The signing key is new each time, which ends every older space,
// so those are removed.
func New(ctx context.Context, databaseURL, publicURL string, server *url.URL, limits Limits, log *slog.Logger) (*Sandbox, error) {
	publicURL = strings.TrimSuffix(publicURL, "/")
	login, err := newLogin(publicURL + "/sandbox/login")
	if err != nil {
		return nil, err
	}
	s := &Sandbox{databaseURL: databaseURL, publicURL: publicURL, server: server, limits: limits, log: log, login: login,
		spaces: map[string]*space{}, tokens: float64(limits.Burst), filled: time.Now()}
	s.proxy = &httputil.ReverseProxy{
		Rewrite:        func(r *httputil.ProxyRequest) { r.SetURL(server) },
		ModifyResponse: compress,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				refuse(w, http.StatusRequestEntityTooLarge, s.tooLarge())
				return
			}
			log.Error("the FHIR server did not answer", "error", err)
			refuse(w, http.StatusBadGateway, "the FHIR server did not answer; try again shortly")
		},
	}
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	// These two tables are the record that stays. OpenFMR's own role can't read them.
	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS sandbox_space (
			slug       text PRIMARY KEY,
			created_at timestamptz NOT NULL DEFAULT now(),
			ended_at   timestamptz
		);
		CREATE TABLE IF NOT EXISTS sandbox_use (
			slug     text NOT NULL REFERENCES sandbox_space,
			action   text NOT NULL,
			res_type text NOT NULL,
			outcome  text NOT NULL,
			requests int  NOT NULL,
			PRIMARY KEY (slug, action, res_type, outcome)
		)`); err != nil {
		return nil, err
	}
	var other string
	err = conn.QueryRow(ctx, `SELECT slug FROM tenant WHERE slug NOT IN (SELECT slug FROM sandbox_space) LIMIT 1`).Scan(&other)
	if err == nil {
		return nil, fmt.Errorf("this database has a tenant that is not a sandbox space: %q; the sandbox needs a database of its own", other)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return s, s.removeEnded(ctx)
}

// Handler answers everything: the page, new spaces, and FHIR requests.
func (s *Sandbox) Handler() http.Handler {
	page, err := fs.Sub(files, "page")
	if err != nil {
		panic(err) // built into the program
	}
	static := http.FileServerFS(page)
	mux := http.NewServeMux()
	for _, path := range []string{"GET /{$}", "GET /app.js", "GET /style.css"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Cache-Control", "no-cache")
			static.ServeHTTP(w, r)
		})
	}
	mux.HandleFunc("POST /sandbox/spaces", s.create)
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.Handle("GET /readyz", s.proxy)
	mux.HandleFunc("GET /sandbox/login/.well-known/openid-configuration", s.login.configuration)
	mux.HandleFunc("GET /sandbox/login/keys", s.login.keys)
	mux.HandleFunc("/{space}/fhir/{rest...}", s.limit)
	return mux
}

// Run removes spaces when their time is over, until ctx is cancelled.
func (s *Sandbox) Run(ctx context.Context) {
	tick := time.NewTicker(min(time.Minute, s.limits.Lifetime))
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := s.removeEnded(ctx); err != nil && ctx.Err() == nil {
				s.log.Error("could not remove ended spaces; will try again", "error", err)
			}
		}
	}
}

var errBusy = errors.New("too many spaces")

// reserve takes a place for a new space.
func (s *Sandbox) reserve() (slug string, ends time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.tokens = min(float64(s.limits.Burst), s.tokens+now.Sub(s.filled).Seconds()/s.limits.Every.Seconds())
	s.filled = now
	if s.tokens < 1 || len(s.spaces) >= s.limits.Spaces {
		return "", ends, errBusy
	}
	s.tokens--
	slug, ends = "s-"+strings.ToLower(rand.Text()), now.Add(s.limits.Lifetime)
	s.spaces[slug] = &space{ends: ends}
	return slug, ends, nil
}

func (s *Sandbox) create(w http.ResponseWriter, r *http.Request) {
	slug, ends, err := s.reserve()
	if err != nil {
		w.Header().Set("Retry-After", "60")
		reply(w, http.StatusServiceUnavailable, map[string]any{"error": "The sandbox is full right now. Please try again in a few minutes."})
		return
	}
	token, err := s.open(r.Context(), slug, ends)
	if err != nil {
		s.log.Error("could not make a space", "space", slug, "error", err)
		s.mu.Lock()
		s.spaces[slug].ends = time.Time{} // removed at the next round
		s.mu.Unlock()
		reply(w, http.StatusInternalServerError, map[string]any{"error": "The space could not be made. Please try again."})
		return
	}
	s.log.Info("space created", "space", slug, "ends", ends)
	reply(w, http.StatusCreated, map[string]any{"fhir": s.publicURL + "/" + slug + "/fhir", "token": token, "ends": ends.UTC().Format(time.RFC3339)})
}

// open makes the tenant, fills it with sample records and returns its token.
func (s *Sandbox) open(ctx context.Context, slug string, ends time.Time) (token string, err error) {
	conn, err := pgx.Connect(ctx, s.databaseURL)
	if err != nil {
		return "", err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, `INSERT INTO sandbox_space (slug) VALUES ($1)`, slug); err != nil {
		return "", err
	}
	if _, err := conn.Exec(ctx, `INSERT INTO tenant (slug, name) VALUES ($1, 'Sandbox')`, slug); err != nil {
		return "", err
	}
	// The audience is the space itself, so its token opens no other.
	if _, err := conn.Exec(ctx, `INSERT INTO tenant_issuer (tenant_id, issuer, audience) SELECT tenant_id, $2, slug FROM tenant WHERE slug = $1`,
		slug, s.login.url); err != nil {
		return "", err
	}
	loader, err := s.login.token(slug, "sample", ends) // the record of use leaves these requests out
	if err != nil {
		return "", err
	}
	if err := s.fill(ctx, slug, loader); err != nil {
		return "", err
	}
	return s.login.token(slug, "visitor", ends)
}

var client = &http.Client{Timeout: 30 * time.Second}

func (s *Sandbox) fill(ctx context.Context, slug, token string) error {
	text, err := files.ReadFile("sample.json")
	if err != nil {
		return err
	}
	var records []json.RawMessage
	if err := json.Unmarshal(text, &records); err != nil {
		return err
	}
	for _, record := range records {
		var key struct{ ResourceType, ID string }
		if err := json.Unmarshal(record, &key); err != nil {
			return err
		}
		r, err := http.NewRequestWithContext(ctx, "PUT", s.server.JoinPath(slug, "fhir", key.ResourceType, key.ID).String(), bytes.NewReader(record))
		if err != nil {
			return err
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/fhir+json")
		a, err := client.Do(r)
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(io.LimitReader(a.Body, 1000))
		a.Body.Close()
		if a.StatusCode != http.StatusCreated {
			return fmt.Errorf("sample record %s/%s: status %d: %s", key.ResourceType, key.ID, a.StatusCode, body)
		}
	}
	return nil
}

// limit passes a request on to the ordinary server, unless its space is over or used up.
func (s *Sandbox) limit(w http.ResponseWriter, r *http.Request) {
	reads := r.Method == "GET" || r.Method == "HEAD" || strings.HasSuffix(r.URL.Path, "/_search")
	s.mu.Lock()
	sp := s.spaces[r.PathValue("space")]
	status, message := 0, ""
	switch {
	case sp == nil || time.Now().After(sp.ends):
		status, message = http.StatusNotFound, "this sandbox space does not exist, or its time is over; get a new one at "+s.publicURL
	case r.ContentLength > s.limits.Body:
		status, message = http.StatusRequestEntityTooLarge, s.tooLarge()
	case sp.requests >= s.limits.Requests:
		status, message = http.StatusTooManyRequests, "this space has used all its requests; get a new one at "+s.publicURL
	case !reads && sp.saves >= s.limits.Saves:
		status, message = http.StatusTooManyRequests, fmt.Sprintf("a space can save at most %d times; you can still read and search", s.limits.Saves)
	default:
		sp.requests++
		if !reads {
			sp.saves++
		}
	}
	s.mu.Unlock()
	if status != 0 {
		refuse(w, status, message)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.limits.Body)
	s.proxy.ServeHTTP(w, r)
}

func (s *Sandbox) tooLarge() string {
	return fmt.Sprintf("the sandbox accepts at most %d kB in one request", s.limits.Body>>10)
}

// refuse answers in the form that FHIR clients expect.
func refuse(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/fhir+json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"resourceType": "OperationOutcome",
		"issue": []any{map[string]any{"severity": "error", "code": "processing", "diagnostics": message}}})
}

// removeEnded deletes every space that is over, or that an earlier run of the program left.
func (s *Sandbox) removeEnded(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, s.databaseURL)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	rows, err := conn.Query(ctx, `SELECT slug FROM sandbox_space WHERE ended_at IS NULL`)
	if err != nil {
		return err
	}
	slugs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var failed error
	for _, slug := range slugs {
		s.mu.Lock()
		sp := s.spaces[slug]
		over := sp == nil || time.Now().After(sp.ends)
		s.mu.Unlock()
		if !over {
			continue
		}
		if err := remove(ctx, conn, slug); err != nil {
			failed = errors.Join(failed, fmt.Errorf("space %s: %w", slug, err))
			continue
		}
		s.log.Info("space deleted", "space", slug)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for slug, sp := range s.spaces { // one that never reached the database, or is gone now
		if failed == nil && time.Now().After(sp.ends) {
			delete(s.spaces, slug)
		}
	}
	return failed
}

// remove deletes a space and everything in it, after counting how it was used.
func remove(ctx context.Context, conn *pgx.Conn, slug string) error {
	// First stop new requests. One that is running now can make the rest fail; then the next round does it.
	if _, err := conn.Exec(ctx, `UPDATE tenant SET status = 'suspended' WHERE slug = $1`, slug); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		var id int
		err := tx.QueryRow(ctx, `SELECT tenant_id FROM tenant WHERE slug = $1`, slug).Scan(&id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1::int::text, true)`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO sandbox_use (slug, action, res_type, outcome, requests)
				SELECT $2, action, coalesce(res_type, ''), outcome, count(*) FROM audit_event
				WHERE tenant_id = $1 AND subject <> 'sample' GROUP BY 2, 3, 4`, id, slug); err != nil {
				return err
			}
			for _, table := range []string{"audit_patient", "audit_event", "resource", "search_system", "tenant_issuer", "tenant"} {
				if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE tenant_id = $1`, id); err != nil {
					return fmt.Errorf("%s: %w", table, err)
				}
			}
		}
		_, err = tx.Exec(ctx, `UPDATE sandbox_space SET ended_at = now() WHERE slug = $1`, slug)
		return err
	})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
