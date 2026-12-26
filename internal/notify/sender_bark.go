package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

const defaultBarkServerURL = "https://api.day.app"

var barkClient = newNoRedirectHTTPClient(10 * time.Second)

type barkSender struct {
	id         string
	name       string
	cfg        config.BarkChannelConfig
	httpClient *http.Client
}

func buildBarkSender(ch config.NotifyChannel) (Sender, error) {
	cfg := ch.Config.Bark
	cfg.ServerURL = strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")
	cfg.DeviceKey = strings.TrimSpace(cfg.DeviceKey)
	cfg.Group = strings.TrimSpace(cfg.Group)
	if cfg.ServerURL == "" {
		cfg.ServerURL = defaultBarkServerURL
	}
	if err := validateWebhookURL(cfg.ServerURL); err != nil {
		return nil, fmt.Errorf("server_url: %w", err)
	}
	if cfg.DeviceKey == "" {
		return nil, fmt.Errorf("device_key is required")
	}
	if cfg.Group == "" {
		cfg.Group = "DiskMon"
	}
	id, name := channelIdentity(ch, "bark")
	return &barkSender{id: id, name: name, cfg: cfg, httpClient: barkClient}, nil
}

func (s *barkSender) ChannelID() string   { return s.id }
func (s *barkSender) ChannelType() string { return "bark" }

func (s *barkSender) Send(ctx context.Context, msg Message) error {
	endpoint := s.cfg.ServerURL + "/push"
	body, err := json.Marshal(map[string]interface{}{
		"device_key": s.cfg.DeviceKey,
		"title":      fmt.Sprintf("[%s] %s", msg.Status, msg.Title),
		"body":       fmt.Sprintf("%s\nTime: %s", msg.Body, msg.OccurredAt.UTC().Format(time.RFC3339)),
		"group":      s.cfg.Group,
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
		client = barkClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return sanitizedError(err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxNotifyRespBytes))
	logx.Debugf("notify: bark response channel_id=%s status=%d body=%q", s.id, resp.StatusCode, sanitizeTextForLog(string(respBody)))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("bark returned status %d", resp.StatusCode)
	}
	var ret struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(respBody, &ret); err != nil {
		return fmt.Errorf("bark invalid response: %s", sanitizeErrForLog(err))
	}
	if ret.Code != 0 && ret.Code != 200 {
		return fmt.Errorf("bark send failed: %d %s", ret.Code, sanitizeTextForLog(ret.Message))
	}
	return nil
}
