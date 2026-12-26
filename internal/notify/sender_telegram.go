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
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

const (
	defaultTelegramAPIBase = "https://api.telegram.org"
	maxTelegramTextRunes   = 4090
)

var telegramClient = newNoRedirectHTTPClient(10 * time.Second)

type telegramSender struct {
	id         string
	name       string
	cfg        config.TelegramChannelConfig
	httpClient *http.Client
}

func buildTelegramSender(ch config.NotifyChannel) (Sender, error) {
	cfg := ch.Config.Telegram
	cfg.BotToken = strings.TrimSpace(cfg.BotToken)
	cfg.ChatID = strings.TrimSpace(cfg.ChatID)
	cfg.APIBase = strings.TrimRight(strings.TrimSpace(cfg.APIBase), "/")
	if cfg.BotToken == "" {
		return nil, fmt.Errorf("bot_token is required")
	}
	if cfg.ChatID == "" {
		return nil, fmt.Errorf("chat_id is required")
	}
	if cfg.APIBase != "" {
		if err := validateWebhookURL(cfg.APIBase); err != nil {
			return nil, fmt.Errorf("api_base: %w", err)
		}
	}
	id, name := channelIdentity(ch, "telegram")
	return &telegramSender{id: id, name: name, cfg: cfg, httpClient: telegramClient}, nil
}

func (s *telegramSender) ChannelID() string   { return s.id }
func (s *telegramSender) ChannelType() string { return "telegram" }

func (s *telegramSender) Send(ctx context.Context, msg Message) error {
	base := s.cfg.APIBase
	if base == "" {
		base = defaultTelegramAPIBase
	}
	endpoint := base + "/bot" + url.PathEscape(s.cfg.BotToken) + "/sendMessage"
	text := truncateRunes(fmt.Sprintf("[%s] %s\n%s\nTime: %s", msg.Status, msg.Title, msg.Body, msg.OccurredAt.UTC().Format(time.RFC3339)), maxTelegramTextRunes)
	body, err := json.Marshal(map[string]interface{}{
		"chat_id": s.cfg.ChatID,
		"text":    text,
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
		client = telegramClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return sanitizedError(err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxNotifyRespBytes))
	logx.Debugf("notify: telegram response channel_id=%s status=%d body=%q", s.id, resp.StatusCode, sanitizeTextForLog(string(respBody)))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("telegram returned status %d", resp.StatusCode)
	}
	var ret struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(respBody, &ret); err != nil {
		return fmt.Errorf("telegram invalid response: %s", sanitizeErrForLog(err))
	}
	if !ret.OK {
		return fmt.Errorf("telegram send failed: %s", sanitizeTextForLog(ret.Description))
	}
	return nil
}
