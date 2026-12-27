// Command flagpost runs the Flagpost experiment assignment service.
//
// Configuration is flags, set by the operator: the listen address and
// the treatment allocation in basis points. Allocation is deliberately
// not adjustable through the API; changing the split is a restart with
// new configuration, so every caller always sees one allocation.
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

	"github.com/TallanGroberg/flagpost/internal/httpapi"
	"github.com/TallanGroberg/flagpost/internal/store"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	allocation := flag.Int("allocation", 5000, "share of users assigned to variant B, in basis points (5000 = 50/50)")
	flag.Parse()

	api, err := httpapi.New(store.NewMemoryStore(), *allocation)
	if err != nil {
		log.Fatalf("flagpost: %v", err)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Catch SIGINT and SIGTERM and drain: stop accepting new
	// connections and give in-flight requests a bounded window to
	// finish. Exiting immediately would sever requests mid-flight,
	// and for this service that means events clients believe were
	// recorded but were not. Shutdown drains; Close kills, and is
	// only the fallback when the drain deadline expires.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("flagpost: graceful shutdown timed out, closing: %v", err)
			_ = srv.Close()
		}
	}()

	log.Printf("flagpost: listening on %s, allocation %d basis points to variant B", *addr, *allocation)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("flagpost: %v", err)
	}
	log.Print("flagpost: shutdown complete")
}
