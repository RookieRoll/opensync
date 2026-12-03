// Command opensync is the opensync main service: HTTP on 8023, optional TLS on 8025,
// the embedded frontend, and the SQLite data directory under ./data.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"opensync/internal/auth"
	"opensync/internal/config"
	"opensync/internal/engines"
	"opensync/internal/httpapi"
	"opensync/internal/jobs"
	"opensync/internal/notify"
	"opensync/internal/programupdate"
	"opensync/internal/repository"
	"opensync/internal/scheduler"
	"opensync/internal/settings"
	"opensync/internal/syncing"
	"opensync/internal/webfs"
)

// Version is injected by the build script from version.txt.
var Version = "dev"

func main() {
	dataDir := flag.String("data", "", "data directory (default ./data)")
	worker := flag.Bool("taosync-worker", false, "run under the update supervisor")
	flag.Parse()
	if Version != "dev" && !*worker && os.Getenv("TAO_UPDATE_CHANNEL") == "" {
		base, err := os.Executable()
		if err == nil {
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			err = programupdate.Supervise(ctx, base, os.Args[1:])
		}
		if err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	if err := run(*dataDir); err != nil {
		if errors.Is(err, errRestart) {
			os.Exit(programupdate.RestartExitCode)
		}
		log.Printf("opensync: %v", err)
		os.Exit(1)
	}
}

var errRestart = errors.New("restart requested")

func run(dataDir string) error {
	logger := log.New(os.Stderr, "", log.LstdFlags)

	// Resolve the data directory first: configuration, the database and the
	// language file all live under it (frozen layout: ./data).
	if dataDir == "" {
		dataDir = "data"
	}
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(absData, "log"), 0o755); err != nil {
		return err
	}
	// Run relative to the data directory's parent so the frozen relative paths
	// (locales/, data/...) keep working when the binary is started elsewhere.
	if err := os.Chdir(filepath.Dir(absData)); err != nil {
		return err
	}

	catalogue, err := settings.LoadCatalogue("locales")
	if err != nil {
		return fmt.Errorf("load locales: %w", err)
	}
	languages := settings.NewLanguageStore(catalogue)

	dataDir = absData
	cfg, err := config.Load(config.Options{DataDir: dataDir, Logf: logger.Printf})
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	store, err := repository.Open(cfg.DBPath())
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer store.Close()

	createdPassword, err := repository.Migrate(store.DB(), cfg.Password(), config.DefaultPassword,
		auth.HashPasswordDefault)
	if err != nil {
		return fmt.Errorf("initialize database: %w", err)
	}
	switch {
	case createdPassword != "" && cfg.Password() == config.DefaultPassword:
		logger.Print(catalogue.FormatPositional(languages.Get(), "admin_password_generated",
			createdPassword))
	case createdPassword != "":
		logger.Print(catalogue.Text(languages.Get(), "admin_password_configured"))
	}
	logger.Print(catalogue.Text(languages.Get(), "init_sql"))

	httpPort := cfg.Port()
	httpsListener := httpapi.NewHTTPSListener(filepath.Join(dataDir, "https.pem"), httpPort,
		config.DefaultHTTPSPort, newTLSListener(logger))
	httpapi.SetBuildVersion(Version)
	settings.SetDefaultCatalogue(catalogue)

	// The scheduler owns job timing and run admission. Timeouts come from the frozen
	// "timeout" setting, expressed in hours; zero means no limit.
	engineService := engines.New(store, cfg.Secret())
	defer engineService.Close()
	notifications := notify.New(store, nil)
	registry := scheduler.New(scheduler.Options{
		Completed: func(job repository.Job, outcome jobs.Outcome, counts map[string]int64, stats map[string]any) {
			if err := notifications.TaskCompleted(context.Background(), catalogue, languages.Get(), job, outcome, counts, stats); err != nil {
				logger.Print(catalogue.FormatPositional(languages.Get(), "notify_error", err.Error()))
			}
		},
		Store:       store,
		Clock:       scheduler.RealClock{},
		Logger:      logger,
		TaskTimeout: time.Duration(cfg.Int("timeout")) * time.Hour,
		Runner: syncing.NewRunner(syncing.Deps{
			Store:   store,
			Engines: engineService,
			Config:  cfg,
		}),
	})
	if err := registry.LoadRestore(); err != nil {
		return fmt.Errorf("restore schedule: %w", err)
	}

	// The periodic scheduling loop: one tick per second, so an interval job fires
	// within a second of its due time. It shares the registry with the HTTP layer.
	loop := scheduler.NewLoop(scheduler.LoopOptions{
		Registry: registry,
		Interval: scheduler.DefaultTickInterval,
		Logger:   logger,
	})
	loopCtx, stopLoop := context.WithCancel(context.Background())
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		if runErr := loop.Run(loopCtx); runErr != nil {
			logger.Printf("scheduler loop ended: %v", runErr)
		}
	}()
	// The loop must be stopped on every exit path, including the one where the HTTP
	// server fails before a signal arrives.
	var stopOnce sync.Once
	stopScheduler := func() {
		stopOnce.Do(func() {
			stopLoop()
			select {
			case <-loopDone:
			case <-time.After(loopShutdownGrace):
				logger.Print("scheduler loop did not stop in time")
			}
		})
	}
	defer stopScheduler()

	restart := make(chan struct{}, 1)
	updateDir, channel := os.Getenv("TAO_UPDATE_DIR"), os.Getenv("TAO_UPDATE_CHANNEL")
	update := programupdate.New(programupdate.Options{Version: Version, UpdateDir: updateDir, ChannelDir: channel,
		BeginInstall: registry.BeginProgramUpdate, CancelInstall: registry.CancelProgramUpdate,
		Restart: func() {
			select {
			case restart <- struct{}{}:
			default:
			}
		},
	})
	server := httpapi.New(httpapi.Deps{
		Update:    update,
		Config:    cfg,
		Store:     store,
		Languages: languages,
		Logger:    logger,
		HTTPS:     httpsListener,
		Static:    webfs.Handler(),
		Scheduler: registry,
		Engines:   engineService,
	})

	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", httpPort),
		Handler:           server.Handler(),
		ReadHeaderTimeout: 30 * time.Second,
	}
	listener, err := net.Listen("tcp", httpServer.Addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", httpServer.Addr, err)
	}
	if err := httpsListener.Restore(); err != nil {
		// The frozen restore() logs and continues: a broken pair must not stop the
		// service from serving HTTP.
		logger.Printf("https restore failed: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		if serveErr := httpServer.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
	}()

	logger.Print(catalogue.FormatPositional(languages.Get(), "running_success",
		fmt.Sprintf("http://127.0.0.1:%d/", httpPort)))

	if channel != "" {
		if err := os.WriteFile(filepath.Join(channel, "ready"), []byte("1"), 0600); err != nil {
			return err
		}
	}
	parentGone := make(chan struct{})
	if os.Getenv("TAOSYNC_PARENT_PIPE") == "1" {
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(parentGone) }()
	}
	restarting := false
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	select {
	case serveErr := <-errCh:
		// Stop the scheduler before returning so its runs record a terminal state.
		stopScheduler()
		return serveErr
	case <-signals:
	case <-parentGone:
	case <-restart:
		restarting = true
	}

	// Graceful stop, in this order: stop accepting triggers, wait for the runs in
	// flight to record their terminal state, then stop the HTTP server. Only after
	// that is the database closed (by the deferred store.Close()).
	stopScheduler()
	shutdownCtx, cancel := httpapi.ShutdownContext(5 * time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	if restarting {
		return errRestart
	}
	return nil
}

// loopShutdownGrace bounds how long the process waits for the scheduler loop to
// finish cancelling and recording its in-flight runs.
const loopShutdownGrace = 15 * time.Second

// newTLSListener starts a TLS server on the given port and returns its handle.
func newTLSListener(logger *log.Logger) func(tls.Certificate, int) (httpapi.Closer, error) {
	return func(cert tls.Certificate, port int) (httpapi.Closer, error) {
		server := &http.Server{
			Addr:              fmt.Sprintf(":%d", port),
			ReadHeaderTimeout: 30 * time.Second,
			TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		}
		listener, err := net.Listen("tcp", server.Addr)
		if err != nil {
			return nil, err
		}
		go func() {
			if serveErr := server.ServeTLS(listener, "", ""); serveErr != nil &&
				!errors.Is(serveErr, http.ErrServerClosed) {
				logger.Printf("https: %v", serveErr)
			}
		}()
		return &tlsHandle{server: server}, nil
	}
}

type tlsHandle struct{ server *http.Server }

func (t *tlsHandle) Close() error { return t.server.Close() }
