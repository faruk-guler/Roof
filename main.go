// ROOF: single-binary IPAM + topology monitor with live SSE updates.
// Serves the existing web UI (embedded), the api.php-compatible JSON API,
// and runs the background scan/LLDP poller.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"fantom/internal/api"
	"fantom/internal/auth"
	"fantom/internal/db"
	"fantom/internal/poller"
)

func main() {
	addr := flag.String("addr", ":7663", "listen address")
	dbPath := flag.String("db", "db.sqlite", "SQLite database file")
	tlsCert := flag.String("tls-cert", "", "certificate file (PEM); serves HTTPS together with -tls-key")
	tlsKey := flag.String("tls-key", "", "private key file (PEM)")
	resetRoot := flag.Bool("reset-root", false, "set the root password back to \"root\" and exit (for a forgotten password)")
	flag.Parse()

	if *resetRoot {
		if err := db.Open(*dbPath); err != nil {
			log.Fatalf("Database open failed: %v", err)
		}
		if err := db.ResetRoot(); err != nil {
			log.Fatalf("Reset failed: %v", err)
		}
		db.DB.Close()
		log.Printf("root password is \"root\" again in %s. Sign in and set a new one.", *dbPath)
		return
	}

	useTLS := *tlsCert != "" || *tlsKey != ""
	if useTLS {
		// Checked first, so a wrong path or a mismatched key is reported clearly.
		if _, err := tls.LoadX509KeyPair(*tlsCert, *tlsKey); err != nil {
			log.Fatalf("TLS certificate could not be loaded (-tls-cert and -tls-key are both required): %v", err)
		}
		auth.SecureCookies = true
	}

	if err := db.Open(*dbPath); err != nil {
		log.Fatalf("Database open failed: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api.php", api.Handler)
	mux.HandleFunc("/api/events", api.Events)
	mux.Handle("/", staticFiles())

	srv := &http.Server{
		Addr:              *addr,
		Handler:           securityHeaders(mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// ReadTimeout and WriteTimeout are deliberately not set: /api/events is
		// a long-lived SSE stream that a write timeout would cut off.
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop) // a second Ctrl-C ends the program at once

	scheme, serve := "http", srv.ListenAndServe
	if useTLS {
		scheme = "https"
		serve = func() error { return srv.ListenAndServeTLS(*tlsCert, *tlsKey) }
	}
	log.Printf("ROOF listening on %s (%s, db: %s)", *addr, scheme, *dbPath)
	if err := run(ctx, srv, serve); err != nil {
		log.Fatalf("Listen failed: %v", err)
	}
	log.Print("ROOF stopped")
}

// shutdownTimeout bounds how long running requests and scans may take to end.
const shutdownTimeout = 10 * time.Second

// run serves until ctx is cancelled, then waits for open requests and the
// poller before it closes the database. ListenAndServe returns the moment
// Shutdown starts, so returning with it used to cut both off.
func run(ctx context.Context, srv *http.Server, serve func() error) error {
	// Requests see the cancellation too: that is what ends the SSE streams.
	srv.BaseContext = func(net.Listener) context.Context { return ctx }

	pollerDone := make(chan struct{})
	go func() {
		defer close(pollerDone)
		poller.Run(ctx)
	}()
	serveErr := make(chan error, 1)
	go func() { serveErr <- serve() }()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	log.Print("ROOF stopping...")
	waitCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(waitCtx); err != nil {
		log.Printf("Shutdown: %v", err)
	}
	select {
	case <-pollerDone:
	case <-waitCtx.Done():
		log.Print("Shutdown: a scan was still running")
	}
	return db.DB.Close()
}

// staticFiles serves the embedded UI without directory listings.
func staticFiles() http.Handler {
	files := http.FileServerFS(WebFS)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
}

// securityHeaders adds the response headers every page needs. A
// Content-Security-Policy is deliberately not set: the embedded UI uses inline
// styles and inline handlers, and a policy cannot be validated without a
// browser pass, so adding one blind risks breaking the login screen.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
