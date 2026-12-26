package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/service"
)

type stubCollector struct{}

func (stubCollector) Reconfigure()                      {}
func (stubCollector) CollectDiskAsync(config.DiskEntry) {}
func (stubCollector) CollectNow()                       {}

func newTestServer(t *testing.T) (*http.Server, *authManager, *config.Config, *db.DB) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("pass1234"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	content := "auth:\n  username: admin\n  password_hash: '" + string(hash) + "'\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.SetInterval(60)
	cfg.SetPort(8080)
	cfg.SetRetentionCount(100)

	database, err := db.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("new db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	svc := service.New(cfg, database, stubCollector{}, nil)
	srv, authMgr := newServerWithAuth(cfg, svc)
	t.Cleanup(authMgr.Close)
	return srv, authMgr, cfg, database
}

func issueSessionCookie(t *testing.T, authMgr *authManager) *http.Cookie {
	t.Helper()
	tok, err := authMgr.createSession(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), "admin")
	if err != nil {
		t.Fatalf("createSession: %v", err)
	}
	return &http.Cookie{Name: sessionCookieName, Value: tok}
}

func TestHealthz_And_SecurityHeaders(t *testing.T) {
	srv, _, _, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if rr.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing X-Frame-Options")
	}
	if !strings.Contains(rr.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("missing strict CSP header: %q", rr.Header().Get("Content-Security-Policy"))
	}
}

func TestAPISmartPathNormalizationAndCSV(t *testing.T) {
	srv, authMgr, _, database := newTestServer(t)
	if err := database.InsertSmartRecord("/dev/sda", `{"temperature":{"current":39},"smart_status":{"passed":true}}`); err != nil {
		t.Fatalf("insert record: %v", err)
	}
	cookie := issueSessionCookie(t, authMgr)

	req := httptest.NewRequest(http.MethodGet, "/api/smart/dev/sda", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/smart/dev/sda, got %d body=%s", rr.Code, rr.Body.String())
	}

	csvReq := httptest.NewRequest(http.MethodGet, "/api/smart/trend.csv?disk=/dev/sda&path=temperature.current", nil)
	csvReq.AddCookie(cookie)
	csvRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(csvRR, csvReq)
	if csvRR.Code != http.StatusOK || !strings.Contains(csvRR.Body.String(), "collected_at,value") {
		t.Fatalf("expected 200 CSV response, got %d body=%s", csvRR.Code, csvRR.Body.String())
	}
}

func TestMetricsEndpoint_AuthAndBearerToken(t *testing.T) {
	srv, authMgr, cfg, _ := newTestServer(t)
	cfg.SetMetrics(config.MetricsConfig{Enabled: true, Public: false, Token: "scrape-secret"})

	unauthReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	unauthRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(unauthRR, unauthReq)
	if unauthRR.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token or session, got %d", unauthRR.Code)
	}

	bearerReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	bearerReq.Header.Set("Authorization", "Bearer scrape-secret")
	bearerRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(bearerRR, bearerReq)
	if bearerRR.Code != http.StatusOK || !strings.Contains(bearerRR.Body.String(), "diskmon_disks_total") {
		t.Fatalf("expected 200 prometheus metrics with bearer token, got %d", bearerRR.Code)
	}

	sessReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	sessReq.AddCookie(issueSessionCookie(t, authMgr))
	sessRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(sessRR, sessReq)
	if sessRR.Code != http.StatusOK {
		t.Fatalf("expected 200 metrics with valid session, got %d", sessRR.Code)
	}
}

func TestAuthMiddleware_API401AndPageRedirect(t *testing.T) {
	srv, _, _, _ := newTestServer(t)

	apiReq := httptest.NewRequest(http.MethodGet, "/api/disks", nil)
	apiRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(apiRR, apiReq)
	if apiRR.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated API, got %d", apiRR.Code)
	}

	pageReq := httptest.NewRequest(http.MethodGet, "/", nil)
	pageRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(pageRR, pageReq)
	if pageRR.Code != http.StatusFound || pageRR.Header().Get("Location") != "/login" {
		t.Fatalf("expected 302 redirect to /login, got %d", pageRR.Code)
	}
}

func TestLogin_StatusCodesAndRateLimit(t *testing.T) {
	srv, _, _, _ := newTestServer(t)

	for i := 0; i < maxLoginFailures; i++ {
		form := url.Values{"username": {"admin"}, "password": {"wrong"}}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "198.51.100.5:12345"
		rr := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on failed login #%d, got %d", i+1, rr.Code)
		}
	}

	form := url.Values{"username": {"admin"}, "password": {"pass1234"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "198.51.100.5:12345"
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after lockout, got %d", rr.Code)
	}
}

func TestAPIDisksAlertsLogsAndMethodEnforcement(t *testing.T) {
	srv, authMgr, _, _ := newTestServer(t)
	cookie := issueSessionCookie(t, authMgr)

	for _, path := range []string{"/api/disks", "/api/alerts", "/api/logs", "/api/report/status"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 for GET %s, got %d", path, rr.Code)
		}
	}

	postReq := httptest.NewRequest(http.MethodPost, "/api/disks", nil)
	postReq.AddCookie(cookie)
	postRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(postRR, postReq)
	if postRR.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST /api/disks, got %d", postRR.Code)
	}

	logoutGet := httptest.NewRequest(http.MethodGet, "/logout", nil)
	logoutGet.AddCookie(cookie)
	logoutRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(logoutRR, logoutGet)
	if logoutRR.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET /logout, got %d", logoutRR.Code)
	}
}

func TestSettingsPage_RedactsWeComSecret(t *testing.T) {
	srv, authMgr, cfg, _ := newTestServer(t)
	cfg.SetNotify(config.Notify{
		Channels: []config.NotifyChannel{
			{
				ID:      "wecom-1",
				Name:    "Ops",
				Type:    "wecom_app",
				Enabled: true,
				Config: config.NotifyChannelConfig{
					WeComApp: config.WeComAppChannelConfig{
						CorpID:  "ww123",
						AgentID: 1001,
						Secret:  "TOP_SECRET_VALUE_NEVER_RENDER",
						ToUser:  "@all",
						MsgType: "text",
					},
				},
			},
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.AddCookie(issueSessionCookie(t, authMgr))
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "TOP_SECRET_VALUE_NEVER_RENDER") {
		t.Fatalf("settings HTML leaked raw WeCom secret")
	}
	if !strings.Contains(rr.Body.String(), `data-secret-configured="true"`) {
		t.Fatalf("expected secret configured marker in settings HTML")
	}
}

func TestAPISettings_ContentTypeRequired(t *testing.T) {
	srv, authMgr, _, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/settings", strings.NewReader(`{}`))
	req.AddCookie(issueSessionCookie(t, authMgr))
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got %d", rr.Code)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["error"] == nil {
		t.Fatalf("expected error envelope")
	}
}

func TestAPIReportSendNow_OK(t *testing.T) {
	srv, authMgr, _, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/report/send-now", nil)
	req.AddCookie(issueSessionCookie(t, authMgr))
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
}

func TestCSRFProtectionAndStaticDirectoryBlocked(t *testing.T) {
	srv, authMgr, _, _ := newTestServer(t)
	cookie := issueSessionCookie(t, authMgr)

	csrfReq := httptest.NewRequest(http.MethodPost, "http://example.com:8080/api/collect", nil)
	csrfReq.Host = "example.com:8080"
	csrfReq.Header.Set("Origin", "http://example.com:3000")
	csrfReq.AddCookie(cookie)
	csrfRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(csrfRR, csrfReq)
	if csrfRR.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-port Origin POST, got %d", csrfRR.Code)
	}

	loginGet := httptest.NewRequest(http.MethodGet, "http://192.0.2.10:18080/login", nil)
	loginGetRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(loginGetRR, loginGet)
	if loginGetRR.Header().Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("expected Referrer-Policy=same-origin, got %q", loginGetRR.Header().Get("Referrer-Policy"))
	}

	form := url.Values{"username": {"admin"}, "password": {"pass1234"}}
	lanLogin := httptest.NewRequest(http.MethodPost, "http://192.0.2.10:18080/login", strings.NewReader(form.Encode()))
	lanLogin.Host = "192.0.2.10:18080"
	lanLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	lanLogin.Header.Set("Origin", "http://192.0.2.10:18080")
	lanLoginRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(lanLoginRR, lanLogin)
	if lanLoginRR.Code != http.StatusFound {
		t.Fatalf("expected 302 login redirect for same-origin LAN POST, got %d", lanLoginRR.Code)
	}

	defaultPortReq := httptest.NewRequest(http.MethodPost, "https://diskmon.example.com/api/collect", nil)
	defaultPortReq.Host = "diskmon.example.com:443"
	defaultPortReq.Header.Set("Origin", "https://diskmon.example.com")
	defaultPortReq.AddCookie(cookie)
	defaultPortRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(defaultPortRR, defaultPortReq)
	if defaultPortRR.Code != http.StatusOK {
		t.Fatalf("expected 200 when default port matches implicit scheme port, got %d", defaultPortRR.Code)
	}

	dirReq := httptest.NewRequest(http.MethodGet, "/static/", nil)
	dirRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(dirRR, dirReq)
	if dirRR.Code != http.StatusNotFound || dirRR.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 404 no-store for /static/, got %d cache=%q", dirRR.Code, dirRR.Header().Get("Cache-Control"))
	}

	unknownAPI := httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil)
	unknownAPI.AddCookie(cookie)
	unknownRR := httptest.NewRecorder()
	srv.Handler.ServeHTTP(unknownRR, unknownAPI)
	if unknownRR.Code != http.StatusNotFound || !strings.Contains(unknownRR.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected JSON 404 for unknown /api/ route, got %d ct=%q", unknownRR.Code, unknownRR.Header().Get("Content-Type"))
	}
}
