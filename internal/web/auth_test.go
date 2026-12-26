package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestShouldSetSecureCookie(t *testing.T) {
	httpReq := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	if shouldSetSecureCookie(httpReq) {
		t.Fatalf("expected secure=false for plain http request")
	}

	httpsReq := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	if !shouldSetSecureCookie(httpsReq) {
		t.Fatalf("expected secure=true for https request")
	}

	proxyReq := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	proxyReq.RemoteAddr = "127.0.0.1:40000"
	proxyReq.Header.Set("X-Forwarded-Proto", "https")
	if shouldSetSecureCookie(proxyReq, nil) {
		t.Fatalf("expected secure=false when X-Forwarded-Proto comes from untrusted peer")
	}
	if !shouldSetSecureCookie(proxyReq, []string{"127.0.0.1"}) {
		t.Fatalf("expected secure=true for proxied https request from trusted proxy")
	}
}

func TestClientIPWithTrustedProxies(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Add("X-Forwarded-For", "198.51.100.9")
	req.Header.Add("X-Forwarded-For", "203.0.113.5, 10.0.0.2")

	if got := clientIPWithTrustedProxies(req, nil); got != "127.0.0.1" {
		t.Fatalf("untrusted proxy should ignore XFF, got %s", got)
	}
	if got := clientIPWithTrustedProxies(req, []string{"127.0.0.1", "10.0.0.0/8"}); got != "203.0.113.5" {
		t.Fatalf("trusted proxy should extract real client IP across multiple XFF headers, got %s", got)
	}
}

func TestAuthManager_SessionLifecycleAndLockoutSweep(t *testing.T) {
	mgr := newAuthManager()
	defer mgr.Close()

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	tok, err := mgr.createSession(rr, req, "admin")
	if err != nil || tok == "" {
		t.Fatalf("createSession failed: %v", err)
	}

	authedReq := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	authedReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: tok})
	if s := mgr.getSession(authedReq); s == nil || s.Username != "admin" {
		t.Fatalf("expected valid session, got %+v", s)
	}

	mgr.invalidateAllSessions()
	if s := mgr.getSession(authedReq); s != nil {
		t.Fatalf("expected session to be invalidated")
	}

	ip := "192.0.2.10"
	for i := 0; i < maxLoginFailures; i++ {
		if !mgr.loginAllowed(ip) {
			t.Fatalf("unexpected early lock at attempt %d", i)
		}
		mgr.recordLoginFailure(ip)
	}
	if mgr.loginAllowed(ip) {
		t.Fatalf("expected IP to be locked after %d failures", maxLoginFailures)
	}

	mgr.recordLoginFailure("192.0.2.11")
	mgr.sweepExpired(time.Now().Add(loginFailureWindow + time.Minute))
	mgr.loginMu.Lock()
	_, exists := mgr.loginState["192.0.2.11"]
	mgr.loginMu.Unlock()
	if exists {
		t.Fatalf("expected stale failure record to be swept")
	}
}
