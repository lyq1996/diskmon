package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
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
	proxyReq.Header.Set("X-Forwarded-Proto", "https")
	if !shouldSetSecureCookie(proxyReq) {
		t.Fatalf("expected secure=true for proxied https request")
	}
}
