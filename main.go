package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/notify"
	"github.com/lyq1996/diskmon/internal/smart"
	"github.com/lyq1996/diskmon/internal/web"
)

func main() {
	cfgPath := "config.yaml"
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}
	if err := cfg.ValidateAuth(); err != nil {
		log.Fatalf("invalid auth config: %v", err)
	}

	database, err := db.New(cfg.DBPath)
	if err != nil {
		log.Fatalf("failed to open database: %v", err)
	}
	defer database.Close()

	notifier := notify.Notifier(notify.Noop{})
	if cfg.GetNotify().WebhookURL != "" {
		notifier = &notify.WebhookNotifier{
			GetURL: func() string {
				return cfg.GetNotify().WebhookURL
			},
		}
	}
	collector := smart.NewCollector(cfg, database, notifier)
	collector.Start()
	defer collector.Stop()

	srv := web.NewServer(cfg, database, collector)
	log.Printf("Starting diskmon on :%d", cfg.Port)

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("HTTP server stopped: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("Shutting down...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("graceful shutdown failed: %v", err)
	}
}
