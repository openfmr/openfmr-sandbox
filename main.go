// Command sandbox lets anyone on the internet try OpenFMR with made-up data.
//
// It runs in front of an ordinary OpenFMR server. Every visitor gets a space: a tenant of their
// own with some sample records, and a token that only opens that tenant. A space is deleted
// after a day. What stays is a count of what it was used for, without anything a visitor typed.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, slog.New(slog.NewJSONHandler(os.Stderr, nil))); err != nil {
		fmt.Fprintln(os.Stderr, "sandbox:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	setting := map[string]string{}
	for _, name := range []string{"SANDBOX_DATABASE_URL", "SANDBOX_PUBLIC_URL", "SANDBOX_OPENFMR_URL", "SANDBOX_LISTEN"} {
		if setting[name] = os.Getenv(name); setting[name] == "" {
			return fmt.Errorf("set the environment variable %s; see README.md", name)
		}
	}
	server, err := url.Parse(setting["SANDBOX_OPENFMR_URL"])
	if err != nil || server.Host == "" {
		return errors.New("SANDBOX_OPENFMR_URL must be a web address, such as http://127.0.0.1:8081")
	}
	s, err := New(ctx, setting["SANDBOX_DATABASE_URL"], setting["SANDBOX_PUBLIC_URL"], server, Defaults, log)
	if err != nil {
		return err
	}
	go s.Run(ctx)
	srv := &http.Server{
		Addr:              setting["SANDBOX_LISTEN"],
		Handler:           onlyHTTPS(setting["SANDBOX_PUBLIC_URL"], s.Handler()),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	stopped := make(chan error, 1)
	go func() {
		<-ctx.Done()
		wait, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		stopped <- srv.Shutdown(wait)
	}()
	log.Info("listening", "address", srv.Addr, "public_url", setting["SANDBOX_PUBLIC_URL"])
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-stopped
}
