// Command taosync-api is the standalone public API service: static release metadata,
// anonymous sync statistics and the Aliyun authorization flow used by the clients.
// It listens on its own port with its own data directory, exactly like the frozen
// Python apiServer it replaces.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"taosync/internal/apisrv"
	"taosync/internal/statscounter"
)

func main() {
	if err := run(); err != nil {
		slog.Error("taosync-api stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "data/config.yaml", "path to the YAML configuration file")
	flag.Parse()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	config, err := apisrv.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	totals, err := statscounter.New(config.StatsDatabase)
	if err != nil {
		return err
	}
	metadata, err := apisrv.LoadReleaseMetadata(config.ReleaseMetadataPath)
	if err != nil {
		return err
	}
	for _, missing := range metadata.Warnings() {
		logger.Warn("Release metadata not published yet; serving an empty manifest",
			"file", missing, "directory", config.ReleaseMetadataPath)
	}
	server := apisrv.New(config, totals, metadata, logger)
	address := net.JoinHostPort(config.Server.Host, strconv.Itoa(config.Server.Port))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	httpServer := &http.Server{Handler: server, ReadHeaderTimeout: 15 * time.Second}
	logger.Info("TaoSync API service listening",
		"address", address,
		"release_metadata", config.ReleaseMetadataPath,
		"stats_database", config.StatsDatabase,
		"pause_new_sessions", config.Server.PauseNewSessions)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Checkpoint the anonymous totals every minute and once more on shutdown, like the
	// frozen periodic callback did; a failed checkpoint is retried by the counter.
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- httpServer.Serve(listener) }()
	for {
		select {
		case err := <-serveErrors:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ticker.C:
			if err := totals.Flush(); err != nil {
				logger.Error("Failed to checkpoint sync totals", "error", err)
			}
		case <-ctx.Done():
			logger.Info("Shutting down TaoSync API service")
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := httpServer.Shutdown(shutdownCtx)
			cancel()
			if flushErr := totals.Close(); flushErr != nil {
				logger.Error("Failed to checkpoint sync totals", "error", flushErr)
			}
			return err
		}
	}
}
