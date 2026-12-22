// Command matchboxd serves a small web app that picks a random movie in
// common between two Letterboxd accounts.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Jellystics/matchboxd/internal/letterboxd"
	"github.com/Jellystics/matchboxd/internal/omdb"
	"github.com/Jellystics/matchboxd/internal/server"
	"github.com/Jellystics/matchboxd/web"
)

// Build information, set at build time with
// -ldflags "-X main.version=v1.2.3 -X main.commit=abc1234 -X main.date=2026-11-23T12:00:00Z".
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	port := flag.String("port", envOr("PORT", "8080"), "HTTP port (env PORT)")
	omdbKey := flag.String("omdb-key", os.Getenv("OMDB_API_KEY"), "OMDb API key for IMDb ratings (env OMDB_API_KEY, optional)")
	cacheTTL := flag.Duration("cache-ttl", 10*time.Minute, "how long Letterboxd pages stay in the memory cache")
	sessionFile := flag.String("session", defaultSessionFile(), "file where the Letterboxd browser session (cookies) is kept (env MATCHBOXD_SESSION)")
	browser := flag.String("browser", envOr("MATCHBOXD_BROWSER", "chrome_152"), "Chrome build whose TLS fingerprint is imitated, e.g. chrome_152 (env MATCHBOXD_BROWSER)")
	flag.Parse()

	if *showVersion {
		fmt.Printf("matchboxd %s (commit %s, built %s)\n", version, commit, date)
		return
	}
	log.Printf("matchboxd %s (commit %s)", version, commit)

	om := omdb.New(*omdbKey)
	if om == nil {
		log.Print("OMDB_API_KEY not set: IMDb ratings are disabled")
	}
	lb := letterboxd.New(*cacheTTL, letterboxd.WithSessionFile(*sessionFile), letterboxd.WithBrowserProfile(*browser))
	defer lb.Close()
	srv := server.New(lb, om, web.FS)

	httpSrv := newHTTPServer(srv.Handler())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, err := net.Listen("tcp", ":"+*port)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("matchboxd listening on http://localhost:%s", *port)
	err = serve(ctx, httpSrv, ln, shutdownTimeout)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		log.Printf("shutdown: requests still running after %s were cut", shutdownTimeout)
	case err != nil:
		lb.Close() // log.Fatal skips the deferred call, and the session must be saved
		log.Fatal(err)
	}
}

// newHTTPServer bounds how long a client can take to send a request, or keep
// an idle connection open. There is no WriteTimeout: drawing a film from large
// sources can take up to the handler's own 90s deadline.
func newHTTPServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// shutdownTimeout is how long in-flight requests get to finish on shutdown.
const shutdownTimeout = 5 * time.Second

// serve runs srv on ln until ctx is done, then returns once the in-flight
// requests have finished, or after drain.
func serve(ctx context.Context, srv *http.Server, ln net.Listener, drain time.Duration) error {
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	// Serve returns as soon as Shutdown starts: only Shutdown itself tells
	// when the requests are done.
	err := srv.Shutdown(shutdownCtx)
	<-served
	return err
}

// defaultSessionFile returns where the cookie jar is stored between runs:
// MATCHBOXD_SESSION, or <user cache dir>/matchboxd/session.json.
func defaultSessionFile() string {
	if v := os.Getenv("MATCHBOXD_SESSION"); v != "" {
		return v
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "matchboxd", "session.json")
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
