package main

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
)

func TestCompress(t *testing.T) {
	long := strings.Repeat("0123456789", 5000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/long":
			fmt.Fprint(w, long)
		case "/cut":
			w.Header().Set("Content-Length", "99999")
			fmt.Fprint(w, long)
		case "/short":
			fmt.Fprint(w, "ok")
		case "/missing":
			http.Error(w, long, 404)
		}
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	proxy := httputil.NewSingleHostReverseProxy(u)
	proxy.ModifyResponse = compress
	front := httptest.NewServer(proxy)
	defer front.Close()

	for _, c := range []struct {
		method, path, accept string
		packed               bool
	}{
		{"GET", "/long", "gzip, br", true},
		{"GET", "/long", "br, GZIP;q=0.5", true},
		{"GET", "/long", "gzip;q=0", false},
		{"GET", "/long", "identity", false},
		{"HEAD", "/long", "gzip", false},
		{"GET", "/short", "gzip", false},
		{"GET", "/missing", "gzip", false},
	} {
		r, _ := http.NewRequest(c.method, front.URL+c.path, nil)
		r.Header.Set("Accept-Encoding", c.accept) // set by hand, so that the client does not unpack
		a, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.Header.Get("Content-Encoding") == "gzip"; got != c.packed {
			t.Errorf("%+v: packed %v", c, got)
		} else if got {
			z, err := gzip.NewReader(a.Body)
			if err != nil {
				t.Fatal(err)
			}
			if b, err := io.ReadAll(z); err != nil || string(b) != long {
				t.Errorf("%+v: %d bytes, %v", c, len(b), err)
			}
		}
		if a.Header.Get("Vary") != "Accept-Encoding" {
			t.Errorf("%+v: Vary = %q", c, a.Header.Get("Vary"))
		}
		a.Body.Close()
	}

	// An answer that was cut off must give an error. The client unpacks this one itself.
	if a, err := http.Get(front.URL + "/cut"); err == nil {
		if _, err := io.ReadAll(a.Body); err == nil {
			t.Error("an answer that was cut off looks complete")
		}
		a.Body.Close()
	}
}
