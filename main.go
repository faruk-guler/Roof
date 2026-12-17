// ROOF: single-binary IPAM + topology monitor with live SSE updates.
// Serves the existing web UI (embedded), the api.php-compatible JSON API,
// and runs the background scan/LLDP poller.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fantom/internal/api"
	"fantom/internal/db"
	"fantom/internal/poller"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	dbPath := flag.String("db", "db.sqlite", "SQLite database file")
	flag.Parse()

	if err := db.Open(*dbPath); err != nil {
		log.Fatalf("Database open failed: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api.php", api.Handler)
	mux.HandleFunc("/api/events", api.Events)
	mux.Handle("/", http.FileServerFS(WebFS))

	// One context drives the poller and the shutdown, so Ctrl-C stops the
	// scanner instead of killing it in the middle of a transaction.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go poller.Run(ctx)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           securityHeaders(mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// ReadTimeout and WriteTimeout are deliberately not set: /api/events is
		// a long-lived SSE stream that a write timeout would cut off.
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("Shutdown: %v", err)
		}
	}()

	log.Printf("ROOF listening on %s (db: %s)", *addr, *dbPath)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("Listen failed: %v", err)
	}
	log.Print("ROOF stopped")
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
