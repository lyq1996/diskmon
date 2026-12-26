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

const webhookRetryBackoff = 300 * time.Millisecond

var webhookClient = newNoRedirectHTTPClient(10 * time.Second)

type webhookSender struct {
	id         string
	name       string
	url        string
	httpClient *http.Client
	backoff    time.Duration
}

func buildWebhookSender(ch config.NotifyChannel) (Sender, error) {
	u := strings.TrimSpace(ch.Config.Webhook.URL)
	if err := validateWebhookURL(u); err != nil {
		return nil, err
	}
	id, name := channelIdentity(ch, "webhook")
	return &webhookSender{
		id:         id,
		name:       name,
		url:        u,
		httpClient: webhookClient,
		backoff:    webhookRetryBackoff,
	}, nil
}

func (s *webhookSender) ChannelID() string   { return s.id }
func (s *webhookSender) ChannelType() string { return "webhook" }

func (s *webhookSender) Send(ctx context.Context, msg Message) error {
	payload := map[string]interface{}{
		"disk":         msg.Disk,
		"status":       msg.Status,
		"title":        msg.Title,
		"message":      msg.Body,
		"collected_at": msg.OccurredAt.UTC().Format(time.RFC3339),
		"channel": map[string]string{
			"id":   s.id,
			"name": s.name,
			"type": s.ChannelType(),
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		logx.Errorf("notify: webhook marshal payload failed channel_id=%s err=%v", s.id, err)
		return err
	}

	client := s.httpClient
	if client == nil {
		client = webhookClient
	}

	var lastErr error
	logx.Infof("notify: webhook send start channel_id=%s url=%s status=%s disk=%s payload_bytes=%d", s.id, sanitizeURLForLog(s.url), msg.Status, msg.Disk, len(body))
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			if ctx.Err() != nil {
				return sanitizedError(ctx.Err())
			}
			if s.backoff > 0 {
				timer := time.NewTimer(s.backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return sanitizedError(ctx.Err())
				case <-timer.C:
				}
			}
		}
		logx.Debugf("notify: webhook attempt channel_id=%s attempt=%d", s.id, attempt+1)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
		if err != nil {
			logx.Errorf("notify: webhook request build failed channel_id=%s attempt=%d err=%s", s.id, attempt+1, sanitizeErrForLog(err))
			return sanitizedError(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			logx.Warnf("notify: webhook attempt failed channel_id=%s attempt=%d err=%s", s.id, attempt+1, sanitizeErrForLog(err))
			lastErr = sanitizedError(err)
			if ctx.Err() != nil {
				return lastErr
			}
			continue
		}
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxNotifyRespBytes))
		_ = resp.Body.Close()
		logx.Debugf("notify: webhook response channel_id=%s attempt=%d status_code=%d body=%q", s.id, attempt+1, resp.StatusCode, sanitizeTextForLog(string(bodyBytes)))
		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("webhook returned status %d", resp.StatusCode)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			logx.Warnf("notify: webhook response non-retryable channel_id=%s attempt=%d status_code=%d", s.id, attempt+1, resp.StatusCode)
			return fmt.Errorf("webhook returned status %d", resp.StatusCode)
		}
		logx.Infof("notify: webhook send ok channel_id=%s attempts=%d", s.id, attempt+1)
		return nil
	}
	if lastErr != nil {
		logx.Errorf("notify: webhook send failed channel_id=%s err=%s", s.id, sanitizeErrForLog(lastErr))
		return lastErr
	}
	logx.Errorf("notify: webhook send failed channel_id=%s err=unknown", s.id)
	return fmt.Errorf("webhook send failed")
}
