package web

import (
	"fmt"
	"io/fs"
	"net/http"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/service"
	"github.com/lyq1996/diskmon/internal/smart"
)

type securityHeadersMiddleware struct {
	next http.Handler
}

func (m securityHeadersMiddleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
	if r.TLS != nil {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	}
	m.next.ServeHTTP(w, r)
}

func NewServer(cfg *config.Config, database *db.DB, collector *smart.Collector, reporter service.Reporter) *http.Server {
	templates, err := initTemplates()
	if err != nil {
		panic(err)
	}
	svc := service.New(cfg, database, collector, reporter)
	h := &handler{
		cfg:       cfg,
		svc:       svc,
		templates: templates,
	}
	logx.Infof("web: server init host=%s port=%d", cfg.GetHost(), cfg.GetPort())
	staticRoot, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		panic(err)
	}

	mux := http.NewServeMux()
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticRoot))))
	mux.HandleFunc("/login", h.handleLogin)
	mux.HandleFunc("/logout", h.handleLogout)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			jsonError(w, r, "method not allowed", http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED")
			return
		}
		if err := svc.Ping(); err != nil {
			logx.Warnf("web: health check failed err=%v", err)
			jsonError(w, r, "unhealthy", http.StatusServiceUnavailable, "UNAVAILABLE")
			return
		}
		writeAPI(w, http.StatusOK, apiResponse{Data: map[string]string{"status": "ok"}})
	})
	mux.HandleFunc("/", requireAuth(h.handleDashboard))
	mux.HandleFunc("/settings", requireAuth(h.handleSettings))
	mux.HandleFunc("/api/settings", requireAuth(h.handleAPISettings))
	mux.HandleFunc("/api/notify/test", requireAuth(h.handleAPINotifyTest))
	mux.HandleFunc("/api/smart/history", requireAuth(h.handleAPISmartHistory))
	mux.HandleFunc("/api/smart/record", requireAuth(h.handleAPISmartRecord))
	mux.HandleFunc("/api/smart/trend", requireAuth(h.handleAPISmartTrend))
	mux.HandleFunc("/api/smart/", requireAuth(h.handleAPISmart))
	mux.HandleFunc("/api/collect", requireAuth(h.handleAPICollect))
	mux.HandleFunc("/api/report/send-now", requireAuth(h.handleAPIReportSendNow))
	mux.HandleFunc("/api/report/status", requireAuth(h.handleAPIReportStatus))

	return &http.Server{
		Addr:         fmt.Sprintf("%s:%d", cfg.GetHost(), cfg.GetPort()),
		Handler:      securityHeadersMiddleware{next: mux},
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
}
