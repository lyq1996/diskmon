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
	"strings"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

var feishuClient = newNoRedirectHTTPClient(10 * time.Second)

type feishuSender struct {
	id         string
	name       string
	cfg        config.FeishuChannelConfig
	httpClient *http.Client
}

func buildFeishuSender(ch config.NotifyChannel) (Sender, error) {
	cfg := ch.Config.Feishu
	cfg.WebhookURL = strings.TrimSpace(cfg.WebhookURL)
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	if err := validateWebhookURL(cfg.WebhookURL); err != nil {
		return nil, err
	}
	id, name := channelIdentity(ch, "feishu")
	return &feishuSender{id: id, name: name, cfg: cfg, httpClient: feishuClient}, nil
}

func (s *feishuSender) ChannelID() string   { return s.id }
func (s *feishuSender) ChannelType() string { return "feishu" }

func (s *feishuSender) Send(ctx context.Context, msg Message) error {
	content := fmt.Sprintf("[%s] %s\n%s\nTime: %s", msg.Status, msg.Title, msg.Body, msg.OccurredAt.UTC().Format(time.RFC3339))
	payload := map[string]interface{}{
		"msg_type": "text",
		"content":  map[string]string{"text": content},
	}
	if s.cfg.Secret != "" {
		ts := fmt.Sprintf("%d", time.Now().Unix())
		mac := hmac.New(sha256.New, []byte(ts+"\n"+s.cfg.Secret))
		payload["timestamp"] = ts
		payload["sign"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return sanitizedError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := s.httpClient
	if client == nil {
		client = feishuClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return sanitizedError(err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxNotifyRespBytes))
	logx.Debugf("notify: feishu response channel_id=%s status=%d body=%q", s.id, resp.StatusCode, sanitizeTextForLog(string(respBody)))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("feishu returned status %d", resp.StatusCode)
	}
	var ret struct {
		Code          int    `json:"code"`
		StatusCode    int    `json:"StatusCode"`
		Msg           string `json:"msg"`
		StatusMessage string `json:"StatusMessage"`
	}
	if err := json.Unmarshal(respBody, &ret); err != nil {
		return fmt.Errorf("feishu invalid response: %s", sanitizeErrForLog(err))
	}
	if ret.Code != 0 || ret.StatusCode != 0 {
		code := ret.Code
		if code == 0 {
			code = ret.StatusCode
		}
		errMsg := strings.TrimSpace(ret.Msg)
		if errMsg == "" {
			errMsg = strings.TrimSpace(ret.StatusMessage)
		}
		return fmt.Errorf("feishu send failed: %d %s", code, sanitizeTextForLog(errMsg))
	}
	return nil
}
