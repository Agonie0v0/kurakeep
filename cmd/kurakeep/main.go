package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/api"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
)

func main() {
	dataDir := envOrFirst([]string{"KURAKEEP_DATA_DIR", "RINSE_DATA_DIR"}, "./data")
	port := envOrFirst([]string{"KURAKEEP_PORT", "RINSE_PORT"}, "8080")
	port = strings.TrimPrefix(strings.TrimSpace(port), ":")
	if port == "" {
		port = "8080"
	}

	initialPwd := envOrFirst([]string{"KURAKEEP_PASSWORD", "RINSE_PASSWORD", "WEB_PASSWORD"}, "kurakeep")

	database, err := db.Open(dataDir)
	if err != nil {
		log.Fatalf("open database (%s): %v", dataDir, err)
	}
	defer func() {
		if closeErr := database.Close(); closeErr != nil {
			log.Printf("close database error: %v", closeErr)
		}
	}()

	hub := engine.NewHub()
	eng := engine.New(database, hub)

	appCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	eng.Start(appCtx)
	defer eng.Stop()

	apiServer, err := api.NewServer(database, eng, api.WithInitialPassword(initialPwd))
	if err != nil {
		log.Fatalf("init api server: %v", err)
	}

	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           apiServer,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("KuraKeep listening on http://0.0.0.0:%s (data=%s)", port, database.Path())
		if serveErr := httpServer.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case <-appCtx.Done():
		log.Printf("shutting down KuraKeep...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			log.Printf("http shutdown error: %v", err)
		}
	case serveErr := <-errCh:
		if serveErr != nil {
			log.Printf("http server error: %v", serveErr)
			os.Exit(1)
		}
	}
}

func envOrFirst(keys []string, fallback string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return fallback
}
