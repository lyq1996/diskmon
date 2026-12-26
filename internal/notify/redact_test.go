package notify

import (
	"errors"
	"strings"
	"testing"
)

func TestSanitizeURLForLog_MasksQueryAndUserInfo(t *testing.T) {
	raw := "https://user:pass@example.com/callback?access_token=abc123&foo=bar"
	safe := sanitizeURLForLog(raw)

	if strings.Contains(safe, "abc123") || strings.Contains(safe, "bar") {
		t.Fatalf("expected query values to be masked, got: %s", safe)
	}
	if strings.Contains(safe, "user") || strings.Contains(safe, "pass") {
		t.Fatalf("expected user info to be masked, got: %s", safe)
	}
	if !strings.Contains(safe, "access_token=%2A%2A%2A") {
		t.Fatalf("expected masked access_token in url, got: %s", safe)
	}
}

func TestSanitizeTextForLog_MasksSensitiveTokens(t *testing.T) {
	text := `request failed: Get "https://qyapi.weixin.qq.com/cgi-bin/gettoken?corpid=corp&corpsecret=my-secret": tls: x509` +
		` payload={"access_token":"abc","token":"def","password":"p"} authorization: Bearer xyz`
	safe := sanitizeTextForLog(text)

	for _, needle := range []string{"my-secret", "abc", "def", "Bearer xyz"} {
		if strings.Contains(safe, needle) {
			t.Fatalf("expected %q to be redacted, got: %s", needle, safe)
		}
	}
	if !strings.Contains(safe, "corpsecret=***") {
		t.Fatalf("expected corpsecret mask, got: %s", safe)
	}
	for _, expected := range []string{`"access_token":"***"`, `"token":"***"`, `"password":"***"`, "authorization: ***"} {
		if !strings.Contains(safe, expected) {
			t.Fatalf("expected %q in redacted output, got: %s", expected, safe)
		}
	}
}

func TestSanitizedError_ReturnsRedactedMessage(t *testing.T) {
	err := errors.New("Get \"https://host/path?token=abc\": tls: failed")
	safe := sanitizedError(err)
	if safe == nil {
		t.Fatalf("expected non-nil error")
	}
	if strings.Contains(safe.Error(), "abc") {
		t.Fatalf("expected token to be masked, got: %s", safe.Error())
	}
}

func TestSanitizeTextForLog_MalformedURLNoRecursionAndHookRedaction(t *testing.T) {
	malformed := "bad url http://%zz and https://open.feishu.cn/open-apis/bot/v2/hook/secret-hook-123#access_token=frag999\npassword_hash: $2a$10$secret"
	safe := SanitizeTextForLog(malformed)
	for _, leaked := range []string{"secret-hook-123", "frag999", "$2a$10$secret"} {
		if strings.Contains(safe, leaked) {
			t.Fatalf("expected %q to be redacted, got: %s", leaked, safe)
		}
	}
}
