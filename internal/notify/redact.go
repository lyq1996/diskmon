package notify

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var (
	urlPattern         = regexp.MustCompile(`https?://[^\s"']+`)
	queryTokenPattern  = regexp.MustCompile(`(?i)(corpsecret|access_token|token|secret|password|passwd|pwd|api_key|apikey)=([^&\s"']+)`)
	jsonTokenPattern   = regexp.MustCompile(`(?i)"(corpsecret|access_token|token|secret|password|passwd|pwd|api_key|apikey)"\s*:\s*"[^"]*"`)
	headerTokenPattern = regexp.MustCompile(`(?i)(authorization\s*:\s*)([^,;]+)`)
)

func sanitizeURLForLog(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return sanitizeTextForLog(raw)
	}
	if u.User != nil {
		u.User = url.User("***")
	}
	q := u.Query()
	if len(q) > 0 {
		for k, values := range q {
			for i := range values {
				values[i] = "***"
			}
			q[k] = values
		}
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func sanitizeTextForLog(text string) string {
	out := strings.TrimSpace(text)
	if out == "" {
		return out
	}
	out = urlPattern.ReplaceAllStringFunc(out, sanitizeURLForLog)
	out = queryTokenPattern.ReplaceAllString(out, `$1=***`)
	out = jsonTokenPattern.ReplaceAllString(out, `"$1":"***"`)
	out = headerTokenPattern.ReplaceAllString(out, `$1***`)
	if len(out) > 1024 {
		out = out[:1024] + "..."
	}
	return out
}

func sanitizeErrForLog(err error) string {
	if err == nil {
		return ""
	}
	return sanitizeTextForLog(err.Error())
}

func sanitizedError(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(sanitizeErrForLog(err))
}
