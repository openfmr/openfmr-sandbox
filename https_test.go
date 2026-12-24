package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOnlyHTTPS(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, c := range []struct {
		public, method, path, proto string
		want                        int
	}{
		{"https://sandbox.example", "GET", "/", "https", 200},
		{"https://sandbox.example", "GET", "/readyz", "", 200},
		{"https://sandbox.example", "GET", "/", "http", 308},
		{"https://sandbox.example", "POST", "/", "http", 403},
		{"https://sandbox.example", "POST", "/sandbox/spaces", "http", 403},
		{"https://sandbox.example", "GET", "/s-a/fhir/Patient", "http", 403},
		{"http://127.0.0.1:8080", "GET", "/", "http", 200},
	} {
		r := httptest.NewRequest(c.method, "http://other.example"+c.path, nil)
		if c.proto != "" {
			r.Header.Set("X-Forwarded-Proto", c.proto)
		}
		w := httptest.NewRecorder()
		onlyHTTPS(c.public, ok).ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%+v: status %d", c, w.Code)
		}
		if to := w.Header().Get("Location"); c.want == 308 && to != "https://sandbox.example/" {
			t.Errorf("sent to %q", to)
		}
	}
}
