package main

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
)

// compress makes the server's longer answers smaller for clients that accept gzip. The list of
// what the server can do is 300 kB, which takes seconds on a slow connection.
func compress(a *http.Response) error {
	h := a.Header
	h.Add("Vary", "Accept-Encoding")
	if a.Request.Method == http.MethodHead || a.StatusCode != http.StatusOK || h.Get("Content-Encoding") != "" ||
		a.ContentLength >= 0 && a.ContentLength < 1024 || !acceptsGzip(a.Request.Header) {
		return nil
	}
	plain := a.Body
	r, w := io.Pipe()
	go func() {
		defer plain.Close()
		z, _ := gzip.NewWriterLevel(w, gzip.BestSpeed) // the sandbox has little CPU time
		_, err := io.Copy(z, plain)
		if err == nil {
			err = z.Close()
		}
		w.CloseWithError(err) // an answer that was cut off must not look complete
	}()
	a.Body, a.ContentLength = r, -1
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	return nil
}

func acceptsGzip(h http.Header) bool {
	for _, coding := range strings.Split(strings.Join(h.Values("Accept-Encoding"), ","), ",") {
		name, weight, _ := strings.Cut(strings.ReplaceAll(strings.ToLower(coding), " ", ""), ";")
		if name == "gzip" {
			return strings.Trim(strings.TrimPrefix(weight, "q="), "0.") != "" || weight == ""
		}
	}
	return false
}
