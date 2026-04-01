package web

import (
	"fmt"
	"net/http"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/smart"
)

func NewServer(cfg *config.Config, cfgPath string, database *db.DB, collector *smart.Collector) *http.Server {
	h := &handler{
		cfg:       cfg,
		cfgPath:   cfgPath,
		db:        database,
		collector: collector,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/login", h.handleLogin)
	mux.HandleFunc("/logout", h.handleLogout)
	mux.HandleFunc("/", requireAuth(h.handleDashboard))
	mux.HandleFunc("/settings", requireAuth(h.handleSettings))
	mux.HandleFunc("/api/settings", requireAuth(h.handleAPISettings))
	mux.HandleFunc("/api/account", requireAuth(h.handleAPIAccount))
	mux.HandleFunc("/api/smart/history", requireAuth(h.handleAPISmartHistory))
	mux.HandleFunc("/api/smart/record", requireAuth(h.handleAPISmartRecord))
	mux.HandleFunc("/api/smart/trend", requireAuth(h.handleAPISmartTrend))
	mux.HandleFunc("/api/smart/", requireAuth(h.handleAPISmart))
	mux.HandleFunc("/api/collect", requireAuth(h.handleAPICollect))

	return &http.Server{
		Addr:    fmt.Sprintf(":%d", cfg.GetPort()),
		Handler: mux,
	}
}
