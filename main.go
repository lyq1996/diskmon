package main

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/notify"
	"github.com/lyq1996/diskmon/internal/report"
	"github.com/lyq1996/diskmon/internal/smart"
	"github.com/lyq1996/diskmon/internal/web"
)

func main() {
	cfgPath := "config.yaml"
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}

	if _, err := exec.LookPath("smartctl"); err != nil {
		logx.Warnf("main: smartctl command not found in PATH, SMART checks may fail")
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		logx.Fatalf("main: failed to load config: %v", err)
	}
	if err := logx.Init(cfg.GetLogLevel(), cfg.GetLogPath()); err != nil {
		logx.Fatalf("main: failed to initialize logger: %v", err)
	}
	logx.Infof("main: startup config=%s log_level=%s log_path=%s", cfgPath, cfg.GetLogLevel(), cfg.GetLogPath())
	if err := cfg.ValidateAuth(); err != nil {
		logx.Fatalf("main: invalid auth config: %v", err)
	}

	database, err := db.New(cfg.DBPath)
	if err != nil {
		logx.Fatalf("main: failed to open database: %v", err)
	}
	defer database.Close()

	collectorNotifier := notify.NewDynamicNotifier(cfg.GetNotify)
	collector := smart.NewCollector(cfg, database, collectorNotifier)
	collector.Start()
	defer collector.Stop()

	reportDispatcher := notify.NewDispatcher(cfg.GetNotify)
	reporter := report.NewScheduler(cfg, database, reportDispatcher)
	reporter.Start()
	defer reporter.Stop()

	srv := web.NewServer(cfg, database, collector, reporter)
	logx.Infof("main: starting diskmon on %s:%d", cfg.GetHost(), cfg.GetPort())

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logx.Errorf("main: HTTP server stopped unexpectedly: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	logx.Infof("main: shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logx.Errorf("main: graceful shutdown failed: %v", err)
	}
}
