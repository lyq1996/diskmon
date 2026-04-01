package web

import (
	"fmt"
	"net/http"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/smart"
)

func NewServer(cfg *config.Config, database *db.DB, collector *smart.Collector) *http.Server {
	templates, err := initTemplates()
	if err != nil {
		panic(err)
	}
	h := &handler{
		cfg:       cfg,
		db:        database,
		collector: collector,
		templates: templates,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/login", h.handleLogin)
	mux.HandleFunc("/logout", h.handleLogout)
	mux.HandleFunc("/", requireAuth(h.handleDashboard))
	mux.HandleFunc("/settings", requireAuth(h.handleSettings))
	mux.HandleFunc("/api/settings", requireAuth(h.handleAPISettings))
	mux.HandleFunc("/api/smart/history", requireAuth(h.handleAPISmartHistory))
	mux.HandleFunc("/api/smart/record", requireAuth(h.handleAPISmartRecord))
	mux.HandleFunc("/api/smart/trend", requireAuth(h.handleAPISmartTrend))
	mux.HandleFunc("/api/smart/", requireAuth(h.handleAPISmart))
	mux.HandleFunc("/api/collect", requireAuth(h.handleAPICollect))

	return &http.Server{
		Addr:         fmt.Sprintf(":%d", cfg.GetPort()),
		Handler:      mux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
}
