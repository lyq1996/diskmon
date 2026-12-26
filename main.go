package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/notify"
	"github.com/lyq1996/diskmon/internal/report"
	"github.com/lyq1996/diskmon/internal/service"
	"github.com/lyq1996/diskmon/internal/smart"
	"github.com/lyq1996/diskmon/internal/web"
)

func main() {
	if err := run(); err != nil {
		logx.Errorf("main: fatal error: %v", err)
		_ = logx.Close()
		os.Exit(1)
	}
}

func run() error {
	cfgPath := "config.yaml"
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	if err := logx.Init(cfg.GetLogLevel(), cfg.GetLogPath()); err != nil {
		return fmt.Errorf("failed to initialize logger: %w", err)
	}
	defer func() { _ = logx.Close() }()

	if _, err := exec.LookPath("smartctl"); err != nil {
		logx.Warnf("main: smartctl command not found in PATH, SMART checks may fail")
	}

	logx.Infof("main: startup config=%s log_level=%s log_path=%s", cfgPath, cfg.GetLogLevel(), cfg.GetLogPath())
	if err := cfg.ValidateAuth(); err != nil {
		return fmt.Errorf("invalid auth config: %w", err)
	}

	database, err := db.New(cfg.GetDBPath())
	if err != nil {
		return fmt.Errorf("failed to open database: %w", err)
	}
	defer database.Close()

	dispatcher := notify.NewDispatcher(cfg.GetNotify)
	defer dispatcher.Close()
	collectorNotifier := notify.NewDynamicNotifierWithDispatcher(dispatcher)
	collector := smart.NewCollector(cfg, database, collectorNotifier)
	collector.Start()
	defer collector.Stop()

	reporter := report.NewScheduler(cfg, database, dispatcher)
	reporter.Start()
	defer reporter.Stop()

	svc := service.New(cfg, database, collector, reporter)
	srv := web.NewServer(cfg, svc)
	listenAddr := net.JoinHostPort(cfg.GetHost(), strconv.Itoa(cfg.GetPort()))
	logx.Infof("main: starting diskmon on %s", listenAddr)

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(quit)

	select {
	case err := <-errCh:
		return fmt.Errorf("HTTP server stopped unexpectedly: %w", err)
	case <-quit:
		logx.Infof("main: shutting down")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logx.Errorf("main: graceful shutdown failed: %v", err)
	}
	return nil
}
