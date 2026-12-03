// Command opensync-api serves static release metadata.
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

	"opensync/internal/apisrv"
)

func main() {
	if err := run(); err != nil {
		slog.Error("opensync-api stopped", "error", err)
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
	metadata, err := apisrv.LoadReleaseMetadata(config.ReleaseMetadataPath)
	if err != nil {
		return err
	}
	for _, missing := range metadata.Warnings() {
		logger.Warn("Release metadata not published yet; serving an empty manifest",
			"file", missing, "directory", config.ReleaseMetadataPath)
	}
	server := apisrv.New(metadata, logger)
	address := net.JoinHostPort(config.Server.Host, strconv.Itoa(config.Server.Port))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	httpServer := &http.Server{Handler: server, ReadHeaderTimeout: 15 * time.Second}
	logger.Info("opensync API service listening",
		"address", address,
		"release_metadata", config.ReleaseMetadataPath)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- httpServer.Serve(listener) }()
	select {
	case err := <-serveErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		logger.Info("Shutting down opensync API service")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := httpServer.Shutdown(shutdownCtx)
		cancel()
		return err
	}
}
