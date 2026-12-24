package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type visitor struct{ FHIR, Token, Ends string }

func connect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// startOpenFMR runs the real server, in the version that go.mod names, on an empty database.
func startOpenFMR(t *testing.T, adminURL, publicURL string) (server *url.URL, ownerURL string) {
	t.Helper()
	program := filepath.Join(t.TempDir(), "openfmr")
	if out, err := exec.Command("go", "build", "-o", program, "github.com/openfmr/openfmr/cmd/openfmr").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	as := func(role string) string {
		u := *u
		u.User, u.Path = url.UserPassword(role, "test"), "/openfmr"
		return u.String()
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	free.Close()
	command := func(name string) *exec.Cmd {
		c := exec.Command(program, name)
		c.Env = append(os.Environ(), "OPENFMR_ADMIN_DATABASE_URL="+adminURL, "OPENFMR_OWNER_DATABASE_URL="+as("openfmr_owner"),
			"OPENFMR_DATABASE_URL="+as("openfmr_app"), "OPENFMR_PUBLIC_URL="+publicURL, "OPENFMR_LISTEN="+address)
		return c
	}
	if out, err := command("migrate").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	serve := command("serve")
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serve.Process.Kill(); _ = serve.Wait() })
	server = &url.URL{Scheme: "http", Host: address}
	for range 100 {
		if a, err := http.Get(server.String() + "/readyz"); err == nil {
			a.Body.Close()
			return server, as("openfmr_owner")
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("OpenFMR did not start")
	return nil, ""
}

// TestSandbox needs an empty PostgreSQL server; test.sh starts one.
func TestSandbox(t *testing.T) {
	adminURL := os.Getenv("SANDBOX_TEST_ADMIN_URL")
	if adminURL == "" {
		t.Skip("needs PostgreSQL: run ./test.sh")
	}
	var handler http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	defer srv.Close()
	server, ownerURL := startOpenFMR(t, adminURL, srv.URL)
	owner := connect(t, ownerURL)
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	limits := Defaults
	limits.Burst, limits.Every, limits.Saves, limits.Requests = 3, time.Hour, 2, 12
	s, err := New(t.Context(), ownerURL, srv.URL, server, limits, log)
	if err != nil {
		t.Fatal(err)
	}
	handler = s.Handler()

	do := func(method, url, token, body string, want int) string {
		t.Helper()
		r, err := http.NewRequest(method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		r.Header.Set("Content-Type", "application/fhir+json")
		a, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		if a.StatusCode != want {
			t.Fatalf("%s %s: status %d, want %d: %.300s", method, url, a.StatusCode, want, b)
		}
		return string(b)
	}
	enter := func() (v visitor) {
		t.Helper()
		if err := json.Unmarshal([]byte(do("POST", srv.URL+"/sandbox/spaces", "", "", 201)), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	for _, path := range []string{"/", "/app.js", "/style.css", "/livez", "/readyz"} {
		do("GET", srv.URL+path, "", "", 200)
	}
	do("POST", srv.URL+"/sandbox/login/token", "", "", 404) // tokens only come with a space
	a, b := enter(), enter()
	if got := do("GET", a.FHIR+"/Observation?patient.name=thapa", a.Token, "", 200); !strings.Contains(got, "bp-bikash") {
		t.Errorf("the sample records are missing: %s", got)
	}
	// Both values must be in the same component: 152 is the systolic pressure, not the diastolic.
	for code, found := range map[string]bool{"8480-6": true, "8462-4": false} {
		got := do("GET", a.FHIR+"/Observation?component-code-value-quantity="+code+"$gt140", a.Token, "", 200)
		if strings.Contains(got, "bp-bikash") != found {
			t.Errorf("%s above 140: found should be %v: %s", code, found, got)
		}
	}

	// Spaces are kept apart.
	do("PUT", a.FHIR+"/Patient/secret", a.Token, `{"resourceType":"Patient","id":"secret","name":[{"family":"Hidden"}]}`, 201)
	do("GET", b.FHIR+"/Patient/secret", b.Token, "", 404)
	do("GET", a.FHIR+"/Patient/secret", b.Token, "", 401)
	do("GET", a.FHIR+"/Patient/secret", "", "", 401)

	// Limits.
	do("POST", b.FHIR+"/Patient", b.Token, `{"resourceType":"Patient","name":[{"text":"`+strings.Repeat("x", 70<<10)+`"}]}`, 413)
	chunked, err := http.NewRequest("POST", b.FHIR+"/Patient", io.MultiReader(strings.NewReader(strings.Repeat(" ", 70<<10)))) // says no length
	if err != nil {
		t.Fatal(err)
	}
	chunked.Header.Set("Authorization", "Bearer "+b.Token)
	chunked.Header.Set("Content-Type", "application/fhir+json")
	if answer, err := http.DefaultClient.Do(chunked); err != nil || answer.StatusCode != 413 {
		t.Errorf("a long request without a length: %v, %v", answer, err)
	}
	do("DELETE", a.FHIR+"/Patient/secret", a.Token, "", 204)
	do("POST", a.FHIR+"/Patient", a.Token, `{"resourceType":"Patient"}`, 429)
	do("GET", a.FHIR+"/Patient?name=private", a.Token, "", 200) // reading still works
	for s.spaces[strings.Split(b.FHIR, "/")[3]].requests < limits.Requests {
		do("GET", b.FHIR+"/Patient/asha", b.Token, "", 200)
	}
	do("GET", b.FHIR+"/Patient/asha", b.Token, "", 429)
	enter()
	do("POST", srv.URL+"/sandbox/spaces", "", "", 503)

	// The end of a space removes all of it, and only it.
	slug := strings.Split(a.FHIR, "/")[3]
	s.mu.Lock()
	s.spaces[slug].ends = time.Now().Add(-time.Second)
	s.mu.Unlock()
	do("GET", a.FHIR+"/Patient/asha", a.Token, "", 404)
	if err := s.removeEnded(t.Context()); err != nil {
		t.Fatal(err)
	}
	admin := connect(t, strings.TrimSuffix(adminURL, "/postgres")+"/openfmr")
	rows, err := admin.Query(t.Context(), `SELECT c.relname::text FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'tenant_id' WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if len(tables) < 14 {
		t.Errorf("only looked at %v", tables)
	}
	for _, table := range tables {
		var gone, left int
		if err := admin.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE tenant_id = 1), count(*) FILTER (WHERE tenant_id = 2) FROM `+table).Scan(&gone, &left); err != nil {
			t.Fatal(err)
		}
		if gone != 0 {
			t.Errorf("%s still has %d rows of the deleted space", table, gone)
		}
		if left == 0 && (table == "resource" || table == "audit_event" || table == "tenant") {
			t.Errorf("%s lost the rows of another space", table)
		}
	}

	// The record of use stays, without what was typed.
	var searches, creates int
	var ended bool
	if err := owner.QueryRow(t.Context(), `SELECT ended_at IS NOT NULL,
		(SELECT sum(requests) FROM sandbox_use u WHERE u.slug = s.slug AND action = 'search'),
		(SELECT sum(requests) FROM sandbox_use u WHERE u.slug = s.slug AND action NOT IN ('search', 'read', 'delete'))
		FROM sandbox_space s WHERE slug = $1`, slug).Scan(&ended, &searches, &creates); err != nil {
		t.Fatal(err)
	}
	if !ended || searches != 4 || creates != 1 { // not the sample records
		t.Errorf("ended %v, %d searches, %d creates", ended, searches, creates)
	}

	// Starting again ends every space. A database with another tenant is refused.
	if _, err := New(t.Context(), ownerURL, srv.URL, server, limits, log); err != nil {
		t.Fatal(err)
	}
	var tenants int
	if err := owner.QueryRow(t.Context(), `SELECT count(*) FROM tenant`).Scan(&tenants); err != nil || tenants != 0 {
		t.Errorf("%d tenants left after a restart (%v)", tenants, err)
	}
	if _, err := owner.Exec(t.Context(), `INSERT INTO tenant (slug, name) VALUES ('clinic', 'Clinic')`); err != nil {
		t.Fatal(err)
	}
	if _, err := New(t.Context(), ownerURL, srv.URL, server, limits, log); err == nil {
		t.Error("the sandbox started on a database that holds a real tenant")
	}
}
