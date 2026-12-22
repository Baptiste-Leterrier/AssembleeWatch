package main

import (
	"context"
	"embed"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// The UI must live at static/index.html (relative to this file) for go:embed.
//
//go:embed static/index.html
var indexHTML []byte

// staticFS serves the front-end assets (charts.js, legis.js…).
//
//go:embed static
var staticFS embed.FS

func main() {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = "assemblee.db"
	}

	store, err := OpenStore(dbPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer store.Close()

	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join("data", "opendata")
	}
	importer := NewImporter(store, dataDir)
	importer.Offline = os.Getenv("OPENDATA_OFFLINE") == "1"

	// `assemblee-watch import` rebuilds the legislature tables and exits.
	if len(os.Args) > 1 && os.Args[1] == "import" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		done := make(chan struct{})
		go func() {
			t := time.NewTicker(5 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-done:
					return
				case <-t.C:
					st := importer.Status()
					log.Printf("%s %d/%d", st.Phase, st.Done, st.Total)
				}
			}
		}()
		err := importer.Run(ctx, true)
		close(done)
		if err != nil {
			log.Fatalf("import: %v", err)
		}
		counts, _ := store.LegisCounts()
		log.Printf("import terminé : %v", counts)
		if notes, err := store.CheckFollows(FollowAmendement, FollowTexte, FollowDepute, FollowGroupe); err == nil && len(notes) > 0 {
			log.Printf("suivis : %d notification(s)", len(notes))
		}
		return
	}

	srv := NewServer(store, NewFetcher())
	srv.importer = importer
	importer.OnImported = func() {
		srv.InvalidateLegisCache()
		srv.PrewarmLegis()
		srv.broadcast("legis", `{"imported":true}`)
		srv.checkFollows(FollowAmendement, FollowTexte, FollowDepute, FollowGroupe)
	}
	go func() {
		// Index computed by an older version of the method (or never).
		if store.ScoresStale() {
			if err := store.ComputeScores(context.Background()); err != nil {
				log.Printf("indice: %v", err)
			}
			srv.InvalidateLegisCache()
		}
		srv.PrewarmLegis() // data from a previous import, if any
		// Catch up with an import made while the server was stopped.
		srv.checkFollows(FollowAmendement, FollowTexte, FollowDepute, FollowGroupe)
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Initial sync runs in the background so the HTTP server is reachable
	// immediately; the UI is notified through SSE once data lands.
	go func() {
		poll := func() {
			pctx, cancel := context.WithTimeout(ctx, pollTimeout)
			defer cancel()
			srv.Poll(pctx)
		}
		poll()
		StartPoller(ctx, 60*time.Second, poll)
	}()

	// Legislature open data: import at startup (no-op when unchanged), then daily.
	if os.Getenv("OPENDATA") != "off" {
		go func() {
			// Every 6h; after a failure (network cut mid-download), retry
			// after 10 min — the partial archive is resumed, not restarted.
			for {
				next := 6 * time.Hour
				if err := importer.Run(ctx, false); err != nil && ctx.Err() == nil {
					next = 10 * time.Minute
					log.Printf("open data: nouvel essai dans %s", next)
				}
				// Meanwhile, hourly: texts the archives do not have yet.
				for deadline := time.Now().Add(next); time.Now().Before(deadline); {
					importer.FillFromSite(ctx)
					select {
					case <-ctx.Done():
						return
					case <-time.After(min(time.Hour, time.Until(deadline))):
					}
				}
			}
		}()
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: /api/events is a long-lived SSE stream.
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("AssembléeWatch · 17e listening on %s", ln.Addr())
		errCh <- httpSrv.Serve(ln)
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http: %v", err)
		}
	case <-ctx.Done():
		log.Printf("shutting down…")
		srv.Shutdown() // release SSE streams
		shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shCtx); err != nil {
			log.Printf("graceful shutdown: %v", err)
			httpSrv.Close()
		}
	}
}
