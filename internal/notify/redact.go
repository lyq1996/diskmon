package notify

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var (
	urlPattern         = regexp.MustCompile(`https?://[^\s"']+`)
	botTokenPattern    = regexp.MustCompile(`(/bot)[^/\s"']+`)
	hookTokenPattern   = regexp.MustCompile(`(/(?:hook|webhooks?)/)[^\s"'?#]+`)
	queryTokenPattern  = regexp.MustCompile(`(?i)(corpsecret|access_token|token|secret|password|passwd|pwd|api_key|apikey|device_key|bot_token|sign)=([^&\s"']+)`)
	jsonTokenPattern   = regexp.MustCompile(`(?i)"(corpsecret|access_token|token|secret|password|passwd|pwd|api_key|apikey|device_key|bot_token|sign)"\s*:\s*"[^"]*"`)
	yamlTokenPattern   = regexp.MustCompile(`(?i)\b(password_hash|corpsecret|access_token|bot_token|device_key|api_key|apikey|secret|password|passwd|pwd|token)\s*:\s*([^\s#\r\n"']+|"[^"]*"|'[^']*')`)
	headerTokenPattern = regexp.MustCompile(`(?i)(authorization\s*:\s*)([^,;\r\n"']+)`)
	bearerTokenPattern = regexp.MustCompile(`(?i)\b(bearer\s+)([^\s,;"'\r\n]+)`)
)

func sanitizeURLForLog(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return sanitizePatternsOnly(raw)
	}
	if u.User != nil {
		u.User = url.User("***")
	}
	u.Path = botTokenPattern.ReplaceAllString(u.Path, `${1}***`)
	u.Path = hookTokenPattern.ReplaceAllString(u.Path, `${1}***`)
	u.Fragment = ""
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

func SanitizeTextForLog(text string) string {
	return sanitizeTextForLog(text)
}

func sanitizePatternsOnly(text string) string {
	out := botTokenPattern.ReplaceAllString(text, `${1}***`)
	out = hookTokenPattern.ReplaceAllString(out, `${1}***`)
	out = queryTokenPattern.ReplaceAllString(out, `$1=***`)
	out = jsonTokenPattern.ReplaceAllString(out, `"$1":"***"`)
	out = yamlTokenPattern.ReplaceAllString(out, `$1: ***`)
	out = headerTokenPattern.ReplaceAllString(out, `$1***`)
	out = bearerTokenPattern.ReplaceAllString(out, `$1***`)
	return truncateRunes(out, 1024)
}

func sanitizeTextForLog(text string) string {
	out := strings.TrimSpace(text)
	if out == "" {
		return out
	}
	out = urlPattern.ReplaceAllStringFunc(out, sanitizeURLForLog)
	return sanitizePatternsOnly(out)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx] + "..."
		}
		count++
	}
	return s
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
