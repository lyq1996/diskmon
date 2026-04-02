package notify

import (
	"bytes"
	"context"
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

var wecomClient = &http.Client{Timeout: 10 * time.Second}

type weComSender struct {
	id   string
	name string
	cfg  config.WeComAppChannelConfig

	tokenMu   sync.Mutex
	token     string
	expiresAt time.Time
}

func buildWeComSender(ch config.NotifyChannel) (Sender, error) {
	if err := validateWeComConfig(ch.Config.WeComApp); err != nil {
		return nil, err
	}
	id, name := channelIdentity(ch, "wecom-app")
	cfg := ch.Config.WeComApp
	if strings.TrimSpace(cfg.MsgType) == "" {
		cfg.MsgType = "text"
	}
	return &weComSender{id: id, name: name, cfg: cfg}, nil
}

func (s *weComSender) ChannelID() string   { return s.id }
func (s *weComSender) ChannelType() string { return "wecom_app" }

func (s *weComSender) Send(ctx context.Context, msg Message) error {
	logx.Infof("notify: wecom send start channel_id=%s corp_id=%s agent_id=%d status=%s disk=%s", s.id, s.cfg.CorpID, s.cfg.AgentID, msg.Status, msg.Disk)
	token, err := s.getToken(ctx)
	if err != nil {
		logx.Warnf("notify: wecom get token failed channel_id=%s err=%s", s.id, sanitizeErrForLog(err))
		return sanitizedError(err)
	}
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
	endpoint := "https://qyapi.weixin.qq.com/cgi-bin/message/send?access_token=" + url.QueryEscape(token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		logx.Errorf("notify: wecom request build failed channel_id=%s err=%s", s.id, sanitizeErrForLog(err))
		return sanitizedError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := wecomClient.Do(req)
	if err != nil {
		logx.Warnf("notify: wecom send request failed channel_id=%s err=%s", s.id, sanitizeErrForLog(err))
		return sanitizedError(err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	logx.Debugf("notify: wecom send response channel_id=%s status_code=%d body=%q", s.id, resp.StatusCode, string(respBody))
	var ret struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(respBody, &ret); err != nil {
		logx.Errorf("notify: wecom send response decode failed channel_id=%s err=%v", s.id, err)
		return err
	}
	if ret.ErrCode != 0 {
		logx.Warnf("notify: wecom send rejected channel_id=%s errcode=%d errmsg=%s", s.id, ret.ErrCode, ret.ErrMsg)
		return fmt.Errorf("wecom send failed: %d %s", ret.ErrCode, ret.ErrMsg)
	}
	logx.Infof("notify: wecom send ok channel_id=%s", s.id)
	return nil
}

func (s *weComSender) getToken(ctx context.Context) (string, error) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	if s.token != "" && time.Now().Before(s.expiresAt) {
		logx.Debugf("notify: wecom token cache hit channel_id=%s expires_at=%s", s.id, s.expiresAt.UTC().Format(time.RFC3339))
		return s.token, nil
	}
	logx.Debugf("notify: wecom token refresh channel_id=%s corp_id=%s", s.id, s.cfg.CorpID)
	endpoint := "https://qyapi.weixin.qq.com/cgi-bin/gettoken?corpid=" + url.QueryEscape(s.cfg.CorpID) + "&corpsecret=" + url.QueryEscape(s.cfg.Secret)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		logx.Errorf("notify: wecom gettoken request build failed channel_id=%s err=%s", s.id, sanitizeErrForLog(err))
		return "", sanitizedError(err)
	}
	resp, err := wecomClient.Do(req)
	if err != nil {
		return "", sanitizedError(err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	logx.Debugf("notify: wecom token response channel_id=%s status_code=%d body_bytes=%d", s.id, resp.StatusCode, len(respBody))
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
		logx.Warnf("notify: wecom token rejected channel_id=%s errcode=%d errmsg=%s", s.id, ret.ErrCode, ret.ErrMsg)
		return "", fmt.Errorf("wecom gettoken failed: %d %s", ret.ErrCode, ret.ErrMsg)
	}
	s.token = ret.AccessToken
	if ret.ExpiresIn <= 120 {
		ret.ExpiresIn = 120
	}
	s.expiresAt = time.Now().Add(time.Duration(ret.ExpiresIn-60) * time.Second)
	logx.Infof("notify: wecom token refreshed channel_id=%s ttl_sec=%d", s.id, ret.ExpiresIn)
	return s.token, nil
}
