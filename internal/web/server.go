package web

import (
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/service"
)

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"

type securityHeadersMiddleware struct {
	next             http.Handler
	trustedProxiesFn func() []string
}

func (m securityHeadersMiddleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r, rid := withRequestID(r)
	if rid != "" {
		w.Header().Set("X-Request-ID", rid)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	var proxies []string
	if m.trustedProxiesFn != nil {
		proxies = m.trustedProxiesFn()
	}
	if shouldSetSecureCookie(r, proxies) {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	}
	m.next.ServeHTTP(w, r)
}

type csrfProtectionMiddleware struct {
	next http.Handler
}

func (m csrfProtectionMiddleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		if !isSameOriginRequest(r) {
			logx.Warnf(
				"web: csrf blocked method=%s path=%q host=%q origin=%q referer=%q sec_fetch_site=%q remote=%s",
				r.Method,
				r.URL.Path,
				r.Host,
				r.Header.Get("Origin"),
				r.Header.Get("Referer"),
				r.Header.Get("Sec-Fetch-Site"),
				r.RemoteAddr,
			)
			if strings.HasPrefix(r.URL.Path, "/api/") {
				jsonError(w, r, "cross-origin request blocked", http.StatusForbidden, "FORBIDDEN")
				return
			}
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	}
	m.next.ServeHTTP(w, r)
}

func isSameOriginRequest(r *http.Request) bool {
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs != "same-origin" && sfs != "none" {
			return false
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" {
			return false
		}
		return sameHostPort(u, r.Host)
	}
	if ref := strings.TrimSpace(r.Header.Get("Referer")); ref != "" {
		u, err := url.Parse(ref)
		if err != nil || u.Host == "" {
			return false
		}
		return sameHostPort(u, r.Host)
	}
	return true
}

func sameHostPort(u *url.URL, reqHost string) bool {
	if u == nil || strings.TrimSpace(u.Host) == "" || strings.TrimSpace(reqHost) == "" {
		return false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	return strings.EqualFold(normalizeHostPort(u.Host, scheme), normalizeHostPort(reqHost, scheme))
}

func normalizeHostPort(hostPort, scheme string) string {
	trimmed := strings.TrimSpace(hostPort)
	host, port, err := net.SplitHostPort(trimmed)
	if err != nil {
		host = strings.Trim(trimmed, "[]")
		if scheme == "https" {
			port = "443"
		} else if scheme == "http" {
			port = "80"
		}
	}
	if port == "" {
		return strings.ToLower(host)
	}
	return net.JoinHostPort(strings.ToLower(host), port)
}

type trackingResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *trackingResponseWriter) WriteHeader(code int) {
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *trackingResponseWriter) Write(p []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(p)
}

type panicRecoveryMiddleware struct {
	next http.Handler
}

func (m panicRecoveryMiddleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tw := &trackingResponseWriter{ResponseWriter: w}
	defer func() {
		if rec := recover(); rec != nil {
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			logx.Errorf("web: handler panic method=%s path=%q panic=%v stack=%s", r.Method, r.URL.Path, rec, string(debug.Stack()))
			if tw.wroteHeader {
				return
			}
			tw.Header().Set("Cache-Control", "no-store")
			if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/healthz" {
				jsonError(tw, r, "internal server error", http.StatusInternalServerError, "INTERNAL")
				return
			}
			http.Error(tw, "internal server error", http.StatusInternalServerError)
		}
	}()
	m.next.ServeHTTP(tw, r)
}

func staticFileHandler(staticRoot fs.FS, cacheHeader string) http.Handler {
	fileServer := http.StripPrefix("/static/", http.FileServer(http.FS(staticRoot)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rel := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(r.URL.Path, "/static/")), "/")
		if rel == "" || rel == "." {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		info, err := fs.Stat(staticRoot, rel)
		if err != nil || info.IsDir() {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", cacheHeader)
		fileServer.ServeHTTP(w, r)
	})
}

type ServerConfig interface {
	GetHost() string
	GetPort() int
}

func NewServer(cfg ServerConfig, svc *service.Service) *http.Server {
	srv, _ := newServerWithAuth(cfg, svc)
	return srv
}

func newServerWithAuth(cfg ServerConfig, svc *service.Service) (*http.Server, *authManager) {
	templates, err := initTemplates()
	if err != nil {
		panic(err)
	}
	authMgr := newAuthManager(svc.GetTrustedProxies)
	h := &handler{
		svc:       svc,
		auth:      authMgr,
		templates: templates,
	}
	listenAddr := net.JoinHostPort(cfg.GetHost(), strconv.Itoa(cfg.GetPort()))
	logx.Infof("web: server init addr=%s", listenAddr)
	staticRoot, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		panic(err)
	}

	mux := http.NewServeMux()
	mux.Handle("/static/", staticFileHandler(staticRoot, "public, max-age=3600"))
	mux.HandleFunc("/login", h.handleLogin)
	mux.HandleFunc("/logout", h.handleLogout)
	mux.HandleFunc("/healthz", h.handleHealthz)
	mux.HandleFunc("/metrics", h.handleMetrics)
	mux.HandleFunc("/", authMgr.requirePageAuth(h.handleDashboard))
	mux.HandleFunc("/settings", authMgr.requirePageAuth(h.handleSettings))
	mux.HandleFunc("/api/disks", authMgr.requireAPIAuth(h.handleAPIDisks))
	mux.HandleFunc("/api/disks/scan", authMgr.requireAPIAuth(h.handleAPIDisksScan))
	mux.HandleFunc("/api/settings", authMgr.requireAPIAuth(h.handleAPISettings))
	mux.HandleFunc("/api/notify/test", authMgr.requireAPIAuth(h.handleAPINotifyTest))
	mux.HandleFunc("/api/smart/history", authMgr.requireAPIAuth(h.handleAPISmartHistory))
	mux.HandleFunc("/api/smart/record", authMgr.requireAPIAuth(h.handleAPISmartRecord))
	mux.HandleFunc("/api/smart/trend", authMgr.requireAPIAuth(h.handleAPISmartTrend))
	mux.HandleFunc("/api/smart/trend.csv", authMgr.requireAPIAuth(h.handleAPISmartTrendCSV))
	mux.HandleFunc("/api/smart/selftest", authMgr.requireAPIAuth(h.handleAPISmartSelfTest))
	mux.HandleFunc("/api/smart/", authMgr.requireAPIAuth(h.handleAPISmart))
	mux.HandleFunc("/api/collect", authMgr.requireAPIAuth(h.handleAPICollect))
	mux.HandleFunc("/api/report/send-now", authMgr.requireAPIAuth(h.handleAPIReportSendNow))
	mux.HandleFunc("/api/report/status", authMgr.requireAPIAuth(h.handleAPIReportStatus))
	mux.HandleFunc("/api/alerts", authMgr.requireAPIAuth(h.handleAPIAlerts))
	mux.HandleFunc("/api/logs", authMgr.requireAPIAuth(h.handleAPILogs))
	mux.HandleFunc("/api/", authMgr.requireAPIAuth(func(w http.ResponseWriter, r *http.Request) {
		jsonError(w, r, "not found", http.StatusNotFound, "NOT_FOUND")
	}))

	srv := &http.Server{
		Addr: listenAddr,
		Handler: panicRecoveryMiddleware{
			next: securityHeadersMiddleware{
				trustedProxiesFn: svc.GetTrustedProxies,
				next:             csrfProtectionMiddleware{next: mux},
			},
		},
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
	srv.RegisterOnShutdown(authMgr.Close)
	return srv, authMgr
}
