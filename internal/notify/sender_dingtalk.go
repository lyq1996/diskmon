package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

var dingTalkClient = newNoRedirectHTTPClient(10 * time.Second)

type dingTalkSender struct {
	id         string
	name       string
	cfg        config.DingTalkChannelConfig
	httpClient *http.Client
}

func buildDingTalkSender(ch config.NotifyChannel) (Sender, error) {
	cfg := ch.Config.DingTalk
	cfg.WebhookURL = strings.TrimSpace(cfg.WebhookURL)
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	if err := validateWebhookURL(cfg.WebhookURL); err != nil {
		return nil, err
	}
	id, name := channelIdentity(ch, "dingtalk")
	return &dingTalkSender{id: id, name: name, cfg: cfg, httpClient: dingTalkClient}, nil
}

func (s *dingTalkSender) ChannelID() string   { return s.id }
func (s *dingTalkSender) ChannelType() string { return "dingtalk" }

func (s *dingTalkSender) Send(ctx context.Context, msg Message) error {
	endpoint := s.cfg.WebhookURL
	if s.cfg.Secret != "" {
		u, err := url.Parse(endpoint)
		if err != nil {
			return sanitizedError(err)
		}
		ts := fmt.Sprintf("%d", time.Now().UnixMilli())
		mac := hmac.New(sha256.New, []byte(s.cfg.Secret))
		_, _ = mac.Write([]byte(ts + "\n" + s.cfg.Secret))
		sign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		q := u.Query()
		q.Set("timestamp", ts)
		q.Set("sign", sign)
		u.RawQuery = q.Encode()
		endpoint = u.String()
	}
	content := fmt.Sprintf("[%s] %s\n%s\nTime: %s", msg.Status, msg.Title, msg.Body, msg.OccurredAt.UTC().Format(time.RFC3339))
	body, err := json.Marshal(map[string]interface{}{
		"msgtype": "text",
		"text":    map[string]string{"content": content},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return sanitizedError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := s.httpClient
	if client == nil {
		client = dingTalkClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return sanitizedError(err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxNotifyRespBytes))
	logx.Debugf("notify: dingtalk response channel_id=%s status=%d body=%q", s.id, resp.StatusCode, sanitizeTextForLog(string(respBody)))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("dingtalk returned status %d", resp.StatusCode)
	}
	var ret struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(respBody, &ret); err != nil {
		return fmt.Errorf("dingtalk invalid response: %s", sanitizeErrForLog(err))
	}
	if ret.ErrCode != 0 {
		return fmt.Errorf("dingtalk send failed: %d %s", ret.ErrCode, sanitizeTextForLog(ret.ErrMsg))
	}
	return nil
}
