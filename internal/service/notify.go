package service

import (
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/notify"
)

type SmartReportStatus struct {
	LastStatus     string `json:"last_status"`
	LastReason     string `json:"last_reason,omitempty"`
	LastError      string `json:"last_error,omitempty"`
	LastAttemptAt  string `json:"last_attempt_at,omitempty"`
	LastSentAt     string `json:"last_sent_at,omitempty"`
	NextRunAt      string `json:"next_run_at,omitempty"`
	ServerTimezone string `json:"server_timezone,omitempty"`
}

func (s *Service) TestNotifyChannel(ch config.NotifyChannel) *ServiceError {
	logx.Infof("service: TestNotifyChannel start id=%q name=%q type=%q enabled=%v", ch.ID, ch.Name, ch.Type, ch.Enabled)
	merged := mergePreservedChannelSecrets([]config.NotifyChannel{ch}, s.cfg.GetNotify().Channels)
	ch = merged[0]
	if ch.ID == "" {
		ch.ID = "test-channel"
	}
	if !ch.Enabled {
		ch.Enabled = true
	}
	if err := notify.SendTestChannel(ch); err != nil {
		safeMsg := notify.SanitizeTextForLog(err.Error())
		logx.Warnf("service: TestNotifyChannel failed id=%q type=%q err=%s", ch.ID, ch.Type, safeMsg)
		return &ServiceError{Code: "BAD_GATEWAY", Message: safeMsg, HTTPStatus: 400}
	}
	logx.Infof("service: TestNotifyChannel ok id=%q type=%q", ch.ID, ch.Type)
	return nil
}

func (s *Service) SendSmartReportNow() *ServiceError {
	if err := s.reporter.SendNow(); err != nil {
		logx.Warnf("service: SendSmartReportNow failed err=%v", err)
		return &ServiceError{Code: "UNAVAILABLE", Message: "smart report task is busy, try again later", HTTPStatus: 503}
	}
	return nil
}

func (s *Service) GetSmartReportStatus() SmartReportStatus {
	raw := s.reporter.GetStatus()
	return SmartReportStatus{
		LastStatus:     raw.LastStatus,
		LastReason:     raw.LastReason,
		LastError:      raw.LastError,
		LastAttemptAt:  formatTimeOrEmpty(raw.LastAttemptAt),
		LastSentAt:     formatTimeOrEmpty(raw.LastSentAt),
		NextRunAt:      formatTimeOrEmpty(raw.NextRunAt),
		ServerTimezone: currentServerTimezone(),
	}
}

func formatTimeOrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
