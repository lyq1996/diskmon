package notify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

const defaultWeComBaseURL = "https://qyapi.weixin.qq.com"

var (
	wecomClient            = newNoRedirectHTTPClient(10 * time.Second)
	defaultWeComTokenCache = newWeComTokenCache()
)

type cachedWeComToken struct {
	token     string
	expiresAt time.Time
}

type weComTokenCache struct {
	mu        sync.Mutex
	refreshMu sync.Mutex
	entries   map[string]cachedWeComToken
}

func newWeComTokenCache() *weComTokenCache {
	return &weComTokenCache{
		entries: make(map[string]cachedWeComToken),
	}
}

func weComCacheKey(baseURL, corpID, secret string) string {
	sum := sha256.Sum256([]byte(baseURL + "\x00" + corpID + "\x00" + secret))
	return hex.EncodeToString(sum[:])
}

func (c *weComTokenCache) get(key string) (string, time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || entry.token == "" || !time.Now().Before(entry.expiresAt) {
		return "", time.Time{}, false
	}
	return entry.token, entry.expiresAt, true
}

func (c *weComTokenCache) set(key, token string, expiresAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = cachedWeComToken{token: token, expiresAt: expiresAt}
}

func (c *weComTokenCache) delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
}

type weComSender struct {
	id         string
	name       string
	cfg        config.WeComAppChannelConfig
	baseURL    string
	httpClient *http.Client
	tokenCache *weComTokenCache
}

func buildWeComSender(ch config.NotifyChannel) (Sender, error) {
	return buildWeComSenderWithCache(ch, defaultWeComTokenCache)
}

func buildWeComSenderWithCache(ch config.NotifyChannel, cache *weComTokenCache) (Sender, error) {
	if err := validateWeComConfig(ch.Config.WeComApp); err != nil {
		return nil, err
	}
	id, name := channelIdentity(ch, "wecom-app")
	cfg := ch.Config.WeComApp
	cfg.CorpID = strings.TrimSpace(cfg.CorpID)
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	cfg.ToUser = strings.TrimSpace(cfg.ToUser)
	cfg.ToParty = strings.TrimSpace(cfg.ToParty)
	cfg.ToTag = strings.TrimSpace(cfg.ToTag)
	cfg.MsgType = strings.ToLower(strings.TrimSpace(cfg.MsgType))
	if cfg.MsgType == "" {
		cfg.MsgType = "text"
	}
	if cache == nil {
		cache = defaultWeComTokenCache
	}
	return &weComSender{
		id:         id,
		name:       name,
		cfg:        cfg,
		baseURL:    defaultWeComBaseURL,
		httpClient: wecomClient,
		tokenCache: cache,
	}, nil
}

func (s *weComSender) ChannelID() string   { return s.id }
func (s *weComSender) ChannelType() string { return "wecom_app" }

func (s *weComSender) Send(ctx context.Context, msg Message) error {
	logx.Infof("notify: wecom send start channel_id=%s corp_id=%s agent_id=%d status=%s disk=%s", s.id, s.cfg.CorpID, s.cfg.AgentID, msg.Status, msg.Disk)
	content := fmt.Sprintf("%s\n%s\nTime: %s", msg.Title, msg.Body, msg.OccurredAt.UTC().Format(time.RFC3339))
	msgType := strings.TrimSpace(strings.ToLower(s.cfg.MsgType))
	if msgType == "" {
		msgType = "text"
	}
	bodyMap := map[string]interface{}{
		"touser":  s.cfg.ToUser,
		"toparty": s.cfg.ToParty,
		"totag":   s.cfg.ToTag,
		"msgtype": msgType,
		"agentid": s.cfg.AgentID,
		"safe":    s.cfg.Safe,
	}
	if msgType == "markdown" {
		bodyMap["markdown"] = map[string]string{"content": content}
	} else {
		bodyMap["text"] = map[string]string{"content": content}
	}
	body, err := json.Marshal(bodyMap)
	if err != nil {
		logx.Errorf("notify: wecom marshal payload failed channel_id=%s err=%v", s.id, err)
		return err
	}

	for attempt := 0; attempt < 2; attempt++ {
		forceRefresh := attempt > 0
		token, err := s.getToken(ctx, forceRefresh)
		if err != nil {
			logx.Warnf("notify: wecom get token failed channel_id=%s err=%s", s.id, sanitizeErrForLog(err))
			return sanitizedError(err)
		}
		errCode, errMsg, err := s.postMessage(ctx, token, body)
		if err != nil {
			return err
		}
		if errCode == 0 {
			logx.Infof("notify: wecom send ok channel_id=%s", s.id)
			return nil
		}
		if attempt == 0 && isWeComTokenInvalidErr(errCode) {
			logx.Warnf("notify: wecom token expired/invalid, refreshing channel_id=%s errcode=%d", s.id, errCode)
			if s.tokenCache != nil {
				s.tokenCache.delete(weComCacheKey(s.apiBaseURL(), s.cfg.CorpID, s.cfg.Secret))
			}
			continue
		}
		logx.Warnf("notify: wecom send rejected channel_id=%s errcode=%d errmsg=%s", s.id, errCode, sanitizeTextForLog(errMsg))
		return fmt.Errorf("wecom send failed: %d %s", errCode, sanitizeTextForLog(errMsg))
	}
	return fmt.Errorf("wecom send failed after token refresh")
}

func (s *weComSender) apiBaseURL() string {
	if strings.TrimSpace(s.baseURL) != "" {
		return strings.TrimRight(s.baseURL, "/")
	}
	return defaultWeComBaseURL
}

func (s *weComSender) client() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return wecomClient
}

func (s *weComSender) postMessage(ctx context.Context, token string, body []byte) (int, string, error) {
	endpoint := s.apiBaseURL() + "/cgi-bin/message/send?access_token=" + url.QueryEscape(token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		logx.Errorf("notify: wecom request build failed channel_id=%s err=%s", s.id, sanitizeErrForLog(err))
		return 0, "", sanitizedError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client().Do(req)
	if err != nil {
		logx.Warnf("notify: wecom send request failed channel_id=%s err=%s", s.id, sanitizeErrForLog(err))
		return 0, "", sanitizedError(err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxNotifyRespBytes))
	logx.Debugf("notify: wecom send response channel_id=%s status_code=%d body=%q", s.id, resp.StatusCode, sanitizeTextForLog(string(respBody)))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, "", fmt.Errorf("wecom send returned status %d", resp.StatusCode)
	}
	var ret struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(respBody, &ret); err != nil {
		logx.Errorf("notify: wecom send response decode failed channel_id=%s err=%v", s.id, err)
		return 0, "", err
	}
	return ret.ErrCode, ret.ErrMsg, nil
}

func (s *weComSender) getToken(ctx context.Context, forceRefresh bool) (string, error) {
	key := weComCacheKey(s.apiBaseURL(), s.cfg.CorpID, s.cfg.Secret)
	if !forceRefresh && s.tokenCache != nil {
		if tok, exp, ok := s.tokenCache.get(key); ok {
			logx.Debugf("notify: wecom token cache hit channel_id=%s expires_at=%s", s.id, exp.UTC().Format(time.RFC3339))
			return tok, nil
		}
	}
	if s.tokenCache != nil {
		s.tokenCache.refreshMu.Lock()
		defer s.tokenCache.refreshMu.Unlock()
		if !forceRefresh {
			if tok, exp, ok := s.tokenCache.get(key); ok {
				logx.Debugf("notify: wecom token cache hit channel_id=%s expires_at=%s", s.id, exp.UTC().Format(time.RFC3339))
				return tok, nil
			}
		}
	}

	logx.Debugf("notify: wecom token refresh channel_id=%s corp_id=%s", s.id, s.cfg.CorpID)
	endpoint := s.apiBaseURL() + "/cgi-bin/gettoken?corpid=" + url.QueryEscape(s.cfg.CorpID) + "&corpsecret=" + url.QueryEscape(s.cfg.Secret)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		logx.Errorf("notify: wecom gettoken request build failed channel_id=%s err=%s", s.id, sanitizeErrForLog(err))
		return "", sanitizedError(err)
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return "", sanitizedError(err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxNotifyRespBytes))
	logx.Debugf("notify: wecom token response channel_id=%s status_code=%d body_bytes=%d", s.id, resp.StatusCode, len(respBody))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("wecom gettoken returned status %d", resp.StatusCode)
	}
	var ret struct {
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(respBody, &ret); err != nil {
		logx.Errorf("notify: wecom token response decode failed channel_id=%s err=%v", s.id, err)
		return "", err
	}
	if ret.ErrCode != 0 {
		logx.Warnf("notify: wecom token rejected channel_id=%s errcode=%d errmsg=%s", s.id, ret.ErrCode, sanitizeTextForLog(ret.ErrMsg))
		return "", fmt.Errorf("wecom gettoken failed: %d %s", ret.ErrCode, sanitizeTextForLog(ret.ErrMsg))
	}
	if strings.TrimSpace(ret.AccessToken) == "" {
		return "", fmt.Errorf("wecom gettoken returned empty access_token")
	}
	ttl := ret.ExpiresIn
	if ttl <= 120 {
		ttl = 120
	}
	expiresAt := time.Now().Add(time.Duration(ttl-60) * time.Second)
	if s.tokenCache != nil {
		s.tokenCache.set(key, ret.AccessToken, expiresAt)
	}
	logx.Infof("notify: wecom token refreshed channel_id=%s ttl_sec=%d", s.id, ttl)
	return ret.AccessToken, nil
}

func isWeComTokenInvalidErr(code int) bool {
	return code == 40001 || code == 40014 || code == 42001
}
