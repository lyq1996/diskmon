package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/notify"
	"github.com/lyq1996/diskmon/internal/smart"
)

func newTestServer(t *testing.T) *http.Server {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("auth:\n  username: admin\n  password_hash: '$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy'\n"), 0o600); err != nil {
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

	collector := smart.NewCollector(cfg, database, notify.Noop{})
	return NewServer(cfg, database, collector, nil)
}

func TestHealthz_And_SecurityHeaders(t *testing.T) {
	srv := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if rr.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing X-Frame-Options")
	}
	var body map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if _, ok := body["data"]; !ok {
		t.Fatalf("expected data envelope")
	}
}

func TestAPISettings_ContentTypeRequired(t *testing.T) {
	srv := newTestServer(t)
	createSession(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), "admin")

	req := httptest.NewRequest(http.MethodPost, "/api/settings", strings.NewReader(`{}`))
	rr := httptest.NewRecorder()
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: firstSessionToken()})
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
	srv := newTestServer(t)
	createSession(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), "admin")

	req := httptest.NewRequest(http.MethodPost, "/api/report/send-now", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: firstSessionToken()})
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["data"] == nil {
		t.Fatalf("expected data envelope")
	}
}

func TestAPIReportStatus_OK(t *testing.T) {
	srv := newTestServer(t)
	createSession(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), "admin")

	req := httptest.NewRequest(http.MethodGet, "/api/report/status", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: firstSessionToken()})
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["data"] == nil {
		t.Fatalf("expected data envelope")
	}
}

func firstSessionToken() string {
	sessionStoreMu.RLock()
	defer sessionStoreMu.RUnlock()
	for token := range sessionStore {
		return token
	}
	return ""
}
