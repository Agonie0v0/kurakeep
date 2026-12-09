package main

import (
	"context"
	"errors"
	"flag"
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
	"github.com/Agonie0v0/kurakeep/internal/updater"
	"github.com/Agonie0v0/kurakeep/internal/version"
)

func main() {
	if isSelfUpdateHelperInvocation(os.Args[1:]) {
		runSelfUpdateHelperMode(os.Args[1:])
		return
	}

	ver := version.Current()
	dataDir := envOrFirst([]string{"KURAKEEP_DATA_DIR", "RINSE_DATA_DIR"}, "./data")
	port := envOrFirst([]string{"KURAKEEP_PORT", "RINSE_PORT"}, "8080")
	port = strings.TrimPrefix(strings.TrimSpace(port), ":")
	if port == "" {
		port = "8080"
	}

	initialUser := envOrFirst([]string{"KURAKEEP_USERNAME", "RINSE_USERNAME", "WEB_USERNAME"}, "admin")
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

	apiServer, err := api.NewServer(
		database,
		eng,
		api.WithInitialUsername(initialUser),
		api.WithInitialPassword(initialPwd),
	)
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
		log.Printf("KuraKeep %s (%s) listening on http://0.0.0.0:%s (data=%s)", ver.Version, ver.ShortCommit, port, database.Path())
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

func isSelfUpdateHelperInvocation(args []string) bool {
	for _, arg := range args {
		if arg == "--self-update-helper" || arg == "-self-update-helper" {
			return true
		}
	}
	return false
}

func runSelfUpdateHelperMode(args []string) {
	fs := flag.NewFlagSet("kurakeep-self-update-helper", flag.ExitOnError)
	_ = fs.Bool("self-update-helper", false, "run one-shot container replacement helper")
	targetID := fs.String("target-id", "", "target container ID")
	targetName := fs.String("target-name", "", "target container name")
	newImage := fs.String("new-image", "", "new image reference")
	dockerSock := fs.String("docker-sock", "/var/run/docker.sock", "docker socket path")
	_ = fs.Parse(args)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	if err := updater.RunSelfUpdateHelper(ctx, updater.HelperOptions{
		TargetID:   *targetID,
		TargetName: *targetName,
		NewImage:   *newImage,
		DockerSock: *dockerSock,
	}); err != nil {
		log.Fatalf("[self-update] helper failed: %v", err)
	}
}
