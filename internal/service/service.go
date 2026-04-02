package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/robfig/cron/v3"
	"golang.org/x/crypto/bcrypt"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/notify"
	"github.com/lyq1996/diskmon/internal/report"
)

type ConfigStore interface {
	GetAuth() config.Auth
	SetAuth(config.Auth)
	GetDiskEntries() []config.DiskEntry
	SetDiskEntries([]config.DiskEntry)
	GetLogPath() string
	GetInterval() int
	GetPort() int
	GetHost() string
	GetRetentionCount() int
	GetNotify() config.Notify
	GetSmartReport() config.SmartReportConfig
	SetLogPath(string)
	SetInterval(int)
	SetPort(int)
	SetHost(string)
	SetRetentionCount(int)
	SetNotify(config.Notify)
	SetSmartReport(config.SmartReportConfig)
	Save() error
}

type SmartStore interface {
	GetLatestSmartRecord(disk string) (*db.SmartRecord, error)
	GetSmartRecords(disk string, limit int) ([]*db.SmartRecord, error)
	GetSmartRecordsMeta(disk string, limit int) ([]*db.SmartRecordMeta, error)
	GetSmartRecordByID(id int64) (*db.SmartRecord, error)
	Ping() error
}

type Collector interface {
	Reconfigure()
	CollectDiskAsync(entry config.DiskEntry)
	CollectNow()
}

type Reporter interface {
	Reconfigure()
	SendNow() error
	GetStatus() report.StatusSnapshot
}

type noopReporter struct{}

func (noopReporter) Reconfigure()   {}
func (noopReporter) SendNow() error { return nil }
func (noopReporter) GetStatus() report.StatusSnapshot {
	return report.StatusSnapshot{LastStatus: report.ReportStatusIdle}
}

type Service struct {
	cfg       ConfigStore
	db        SmartStore
	collector Collector
	reporter  Reporter
}

func New(cfg ConfigStore, database SmartStore, collector Collector, reporters ...Reporter) *Service {
	reporter := Reporter(noopReporter{})
	if len(reporters) > 0 && reporters[0] != nil {
		reporter = reporters[0]
	}
	return &Service{
		cfg:       cfg,
		db:        database,
		collector: collector,
		reporter:  reporter,
	}
}

type SettingsRequest struct {
	Disks           []config.DiskEntry        `json:"disks"`
	Interval        int                       `json:"interval"`
	Port            int                       `json:"port"`
	Host            *string                   `json:"host"`
	LoggingPath     *string                   `json:"logging_path"`
	RetentionCount  int                       `json:"retention_count"`
	NotifyChannels  []config.NotifyChannel    `json:"notify_channels"`
	SmartReport     *config.SmartReportConfig `json:"smart_report"`
	Username        string                    `json:"username"`
	CurrentPassword string                    `json:"current_password"`
	NewPassword     string                    `json:"new_password"`
}

func DecodeSettingsRequest(data []byte) (SettingsRequest, error) {
	var req SettingsRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		logx.Warnf("service: DecodeSettingsRequest decode failed err=%v", err)
		return SettingsRequest{}, err
	}
	if err := dec.Decode(&struct{}{}); err == nil {
		logx.Warnf("service: DecodeSettingsRequest trailing JSON tokens found")
		return SettingsRequest{}, errors.New("invalid JSON")
	} else if err != io.EOF {
		logx.Warnf("service: DecodeSettingsRequest decode tail failed err=%v", err)
		return SettingsRequest{}, err
	}
	logx.Debugf("service: DecodeSettingsRequest ok disks=%d notify_channels=%d", len(req.Disks), len(req.NotifyChannels))
	return req, nil
}

type ServiceError struct {
	Code       string
	Message    string
	HTTPStatus int
}

func (e *ServiceError) Error() string { return e.Message }

type UpdateSettingsResult struct {
	SessionInvalidated bool
}

type SmartRecordMeta struct {
	ID          int64  `json:"id"`
	CollectedAt string `json:"collected_at"`
}

type SmartTrendPoint struct {
	CollectedAt string  `json:"collected_at"`
	Value       float64 `json:"value"`
}

type SmartTrendResult struct {
	Points          []SmartTrendPoint
	TotalRecords    int
	MatchedRecords  int
	NonNumericCount int
}

type SmartReportStatus struct {
	LastStatus    string `json:"last_status"`
	LastReason    string `json:"last_reason,omitempty"`
	LastError     string `json:"last_error,omitempty"`
	LastAttemptAt string `json:"last_attempt_at,omitempty"`
	LastSentAt    string `json:"last_sent_at,omitempty"`
}

func (s *Service) UpdateSettings(req SettingsRequest) (*UpdateSettingsResult, *ServiceError) {
	logx.Infof("service: UpdateSettings start disks=%d interval=%d port=%d retention=%d notify_channels=%d", len(req.Disks), req.Interval, req.Port, req.RetentionCount, len(req.NotifyChannels))
	newInterval := req.Interval
	if newInterval == 0 {
		newInterval = s.cfg.GetInterval()
	}
	newPort := req.Port
	if newPort == 0 {
		newPort = s.cfg.GetPort()
	}
	newHost := s.cfg.GetHost()
	if req.Host != nil {
		newHost = *req.Host
	}
	newRetention := req.RetentionCount
	if newRetention == 0 {
		newRetention = s.cfg.GetRetentionCount()
	}
	newLogPath := s.cfg.GetLogPath()
	if req.LoggingPath != nil {
		newLogPath = strings.TrimSpace(*req.LoggingPath)
	}
	newNotify := s.cfg.GetNotify()
	if req.NotifyChannels != nil {
		newNotify.Channels = req.NotifyChannels
	}
	newSmartReport := s.cfg.GetSmartReport()
	if req.SmartReport != nil {
		newSmartReport = *req.SmartReport
	}

	if newInterval < 60 || newInterval > 365*24*3600 {
		logx.Warnf("service: UpdateSettings invalid interval=%d", newInterval)
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "interval must be between 60 and 31536000 seconds", HTTPStatus: 400}
	}
	if newRetention < 10 || newRetention > 100000 {
		logx.Warnf("service: UpdateSettings invalid retention_count=%d", newRetention)
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "retention_count must be between 10 and 100000", HTTPStatus: 400}
	}
	if newPort < 1 || newPort > 65535 {
		logx.Warnf("service: UpdateSettings invalid port=%d", newPort)
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "port must be between 1 and 65535", HTTPStatus: 400}
	}
	if strings.TrimSpace(newLogPath) == "" {
		logx.Warnf("service: UpdateSettings invalid logging_path empty")
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "logging_path cannot be empty", HTTPStatus: 400}
	}
	newSmartReport.Mode = strings.ToLower(strings.TrimSpace(newSmartReport.Mode))
	if newSmartReport.Mode == "" {
		newSmartReport.Mode = config.SmartReportModeInterval
	}
	if newSmartReport.Mode != config.SmartReportModeInterval && newSmartReport.Mode != config.SmartReportModeCron {
		logx.Warnf("service: UpdateSettings invalid smart_report.mode=%q", newSmartReport.Mode)
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "smart_report.mode must be interval or cron", HTTPStatus: 400}
	}
	if newSmartReport.Mode == config.SmartReportModeInterval {
		if newSmartReport.Interval < 300 || newSmartReport.Interval > 365*24*3600 {
			logx.Warnf("service: UpdateSettings invalid smart_report.interval=%d", newSmartReport.Interval)
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "smart_report.interval must be between 300 and 31536000 seconds", HTTPStatus: 400}
		}
	}
	if newSmartReport.Mode == config.SmartReportModeCron {
		newSmartReport.CronExpr = strings.TrimSpace(newSmartReport.CronExpr)
		if newSmartReport.CronExpr == "" {
			logx.Warnf("service: UpdateSettings invalid smart_report.cron_expr empty")
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "smart_report.cron_expr is required when mode=cron", HTTPStatus: 400}
		}
		parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
		if _, err := parser.Parse(newSmartReport.CronExpr); err != nil {
			logx.Warnf("service: UpdateSettings invalid smart_report.cron_expr=%q err=%v", newSmartReport.CronExpr, err)
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "smart_report.cron_expr is invalid", HTTPStatus: 400}
		}
	}
	for _, d := range req.Disks {
		if !isValidDiskPath(d.Path) {
			logx.Warnf("service: UpdateSettings invalid disk path=%q", d.Path)
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("invalid disk path: %q", d.Path), HTTPStatus: 400}
		}
		if d.Type != "" && !isValidDiskType(d.Type) {
			logx.Warnf("service: UpdateSettings invalid disk type=%q path=%q", d.Type, d.Path)
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("invalid disk type: %q", d.Type), HTTPStatus: 400}
		}
	}
	if _, err := notify.BuildSenders(newNotify.Channels); err != nil {
		logx.Warnf("service: UpdateSettings notify validation failed err=%v", err)
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: err.Error(), HTTPStatus: 400}
	}

	sessionInvalidated := false
	if req.CurrentPassword != "" {
		auth := s.cfg.GetAuth()
		if bcrypt.CompareHashAndPassword([]byte(auth.PasswordHash), []byte(req.CurrentPassword)) != nil {
			logx.Warnf("service: UpdateSettings current password mismatch user=%s", auth.Username)
			return nil, &ServiceError{Code: "UNAUTHENTICATED", Message: "current password is incorrect", HTTPStatus: 401}
		}
		newUsername := req.Username
		if newUsername == "" {
			newUsername = auth.Username
		}
		if len(newUsername) < 1 || len(newUsername) > 64 {
			logx.Warnf("service: UpdateSettings invalid username length=%d", len(newUsername))
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "username must be between 1 and 64 characters", HTTPStatus: 400}
		}
		for _, ch := range newUsername {
			if unicode.IsControl(ch) {
				logx.Warnf("service: UpdateSettings invalid username contains control characters")
				return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "username contains invalid characters", HTTPStatus: 400}
			}
		}
		newAuth := auth
		newAuth.Username = newUsername
		if req.NewPassword != "" {
			if len(req.NewPassword) < 6 {
				logx.Warnf("service: UpdateSettings invalid new password length=%d", len(req.NewPassword))
				return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "new password must be at least 6 characters", HTTPStatus: 400}
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
			if err != nil {
				logx.Errorf("service: UpdateSettings password hash failed err=%v", err)
				return nil, &ServiceError{Code: "INTERNAL", Message: "internal server error", HTTPStatus: 500}
			}
			newAuth.PasswordHash = string(hash)
			sessionInvalidated = true
		} else if newAuth.Username != auth.Username {
			sessionInvalidated = true
		}
		s.cfg.SetAuth(newAuth)
	}

	oldInterval := s.cfg.GetInterval()
	oldSmartReport := s.cfg.GetSmartReport()
	var newDisks []config.DiskEntry
	if req.Disks != nil {
		oldPaths := make(map[string]bool)
		for _, e := range s.cfg.GetDiskEntries() {
			oldPaths[e.Path] = true
		}
		for _, e := range req.Disks {
			if !oldPaths[e.Path] {
				newDisks = append(newDisks, e)
			}
		}
		s.cfg.SetDiskEntries(req.Disks)
	}
	s.cfg.SetInterval(newInterval)
	s.cfg.SetPort(newPort)
	s.cfg.SetHost(newHost)
	s.cfg.SetLogPath(newLogPath)
	s.cfg.SetRetentionCount(newRetention)
	s.cfg.SetNotify(newNotify)
	s.cfg.SetSmartReport(newSmartReport)

	if err := s.cfg.Save(); err != nil {
		logx.Errorf("service: UpdateSettings save failed err=%v", err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "failed to save config", HTTPStatus: 500}
	}
	if newInterval != oldInterval {
		s.collector.Reconfigure()
	}
	if newSmartReport != oldSmartReport {
		s.reporter.Reconfigure()
	}
	for _, e := range newDisks {
		s.collector.CollectDiskAsync(e)
	}
	logx.Infof("service: UpdateSettings done session_invalidated=%v new_disks=%d interval_changed=%v smart_report_changed=%v", sessionInvalidated, len(newDisks), newInterval != oldInterval, newSmartReport != oldSmartReport)
	return &UpdateSettingsResult{SessionInvalidated: sessionInvalidated}, nil
}

func (s *Service) TestNotifyChannel(ch config.NotifyChannel) *ServiceError {
	logx.Infof("service: TestNotifyChannel start id=%s name=%s type=%s enabled=%v", ch.ID, ch.Name, ch.Type, ch.Enabled)
	if ch.ID == "" {
		ch.ID = "test-channel"
	}
	if !ch.Enabled {
		ch.Enabled = true
	}
	if err := notify.SendTestChannel(ch); err != nil {
		logx.Warnf("service: TestNotifyChannel failed id=%s type=%s err=%v", ch.ID, ch.Type, err)
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: err.Error(), HTTPStatus: 400}
	}
	logx.Infof("service: TestNotifyChannel ok id=%s type=%s", ch.ID, ch.Type)
	return nil
}

func (s *Service) CollectNow() { s.collector.CollectNow() }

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
		LastStatus:    raw.LastStatus,
		LastReason:    raw.LastReason,
		LastError:     raw.LastError,
		LastAttemptAt: formatTimeOrEmpty(raw.LastAttemptAt),
		LastSentAt:    formatTimeOrEmpty(raw.LastSentAt),
	}
}

func (s *Service) Ping() error { return s.db.Ping() }

func formatTimeOrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func (s *Service) GetSmartHistory(disk string, limit int) ([]SmartRecordMeta, *ServiceError) {
	logx.Debugf("service: GetSmartHistory start disk=%s limit=%d", disk, limit)
	if strings.TrimSpace(disk) == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk parameter required", HTTPStatus: 400}
	}
	if limit <= 0 {
		limit = 100
	}
	records, err := s.db.GetSmartRecordsMeta(disk, limit)
	if err != nil {
		logx.Errorf("service: GetSmartHistory db failed disk=%s limit=%d err=%v", disk, limit, err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	out := make([]SmartRecordMeta, 0, len(records))
	for _, rec := range records {
		out = append(out, SmartRecordMeta{
			ID:          rec.ID,
			CollectedAt: rec.CollectedAt.Format("2006-01-02T15:04:05Z07:00"),
		})
	}
	logx.Debugf("service: GetSmartHistory done disk=%s records=%d", disk, len(out))
	return out, nil
}

func (s *Service) GetSmartRecordRawByID(id int64) (json.RawMessage, *ServiceError) {
	logx.Debugf("service: GetSmartRecordRawByID start id=%d", id)
	if id <= 0 {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "invalid id", HTTPStatus: 400}
	}
	record, err := s.db.GetSmartRecordByID(id)
	if err != nil {
		logx.Errorf("service: GetSmartRecordRawByID db failed id=%d err=%v", id, err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	if record == nil {
		return nil, &ServiceError{Code: "NOT_FOUND", Message: "record not found", HTTPStatus: 404}
	}
	logx.Debugf("service: GetSmartRecordRawByID done id=%d bytes=%d", id, len(record.RawJSON))
	return json.RawMessage(record.RawJSON), nil
}

func (s *Service) GetLatestSmartRecordRaw(disk string) (json.RawMessage, *ServiceError) {
	logx.Debugf("service: GetLatestSmartRecordRaw start disk=%s", disk)
	if strings.TrimSpace(disk) == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk not specified", HTTPStatus: 400}
	}
	record, err := s.db.GetLatestSmartRecord(disk)
	if err != nil {
		logx.Errorf("service: GetLatestSmartRecordRaw db failed disk=%s err=%v", disk, err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	if record == nil {
		return nil, &ServiceError{Code: "NOT_FOUND", Message: "no data", HTTPStatus: 404}
	}
	logx.Debugf("service: GetLatestSmartRecordRaw done disk=%s bytes=%d", disk, len(record.RawJSON))
	return json.RawMessage(record.RawJSON), nil
}

func (s *Service) GetLatestSmartRecordModel(disk string) (*db.SmartRecord, *ServiceError) {
	logx.Debugf("service: GetLatestSmartRecordModel start disk=%s", disk)
	if strings.TrimSpace(disk) == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk not specified", HTTPStatus: 400}
	}
	record, err := s.db.GetLatestSmartRecord(disk)
	if err != nil {
		logx.Errorf("service: GetLatestSmartRecordModel db failed disk=%s err=%v", disk, err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	if record != nil {
		logx.Debugf("service: GetLatestSmartRecordModel done disk=%s id=%d", disk, record.ID)
	}
	return record, nil
}

func (s *Service) GetSmartTrend(disk, path string, limit int) (*SmartTrendResult, *ServiceError) {
	logx.Debugf("service: GetSmartTrend start disk=%s path=%s limit=%d", disk, path, limit)
	if strings.TrimSpace(disk) == "" || strings.TrimSpace(path) == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk and path parameters required", HTTPStatus: 400}
	}
	if limit <= 0 {
		limit = 100
	}
	records, err := s.db.GetSmartRecords(disk, limit)
	if err != nil {
		logx.Errorf("service: GetSmartTrend db failed disk=%s path=%s limit=%d err=%v", disk, path, limit, err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	points := make([]SmartTrendPoint, 0)
	nonNumeric := 0
	// records are newest-first; reverse to chronological order for chart
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		parsed, err := decodeJSONValue([]byte(rec.RawJSON))
		if err != nil {
			continue
		}
		val, ok := extractValueByPath(parsed, path)
		if !ok {
			continue
		}
		fval, ok := toFloat64(val)
		if !ok {
			nonNumeric++
			continue
		}
		points = append(points, SmartTrendPoint{
			CollectedAt: rec.CollectedAt.Format("2006-01-02T15:04:05Z07:00"),
			Value:       fval,
		})
	}
	result := &SmartTrendResult{
		Points:          points,
		TotalRecords:    len(records),
		MatchedRecords:  len(points),
		NonNumericCount: nonNumeric,
	}
	logx.Debugf("service: GetSmartTrend done disk=%s path=%s points=%d total=%d non_numeric=%d", disk, path, result.MatchedRecords, result.TotalRecords, result.NonNumericCount)
	return result, nil
}

func decodeJSONValue(data []byte) (interface{}, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out interface{}
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// extractValueByPath traverses a decoded JSON value using a dot-separated path.
// Array indices are expressed as numeric segments, e.g. "a.b.0.c".
func extractValueByPath(data interface{}, path string) (interface{}, bool) {
	if path == "" {
		return data, true
	}
	dotIdx := strings.Index(path, ".")
	var key, rest string
	if dotIdx < 0 {
		key = path
	} else {
		key = path[:dotIdx]
		rest = path[dotIdx+1:]
	}
	switch v := data.(type) {
	case map[string]interface{}:
		val, ok := v[key]
		if !ok {
			return nil, false
		}
		if rest == "" {
			return val, true
		}
		return extractValueByPath(val, rest)
	case []interface{}:
		idx, err := strconv.Atoi(key)
		if err != nil || idx < 0 || idx >= len(v) {
			return nil, false
		}
		if rest == "" {
			return v[idx], true
		}
		return extractValueByPath(v[idx], rest)
	default:
		return nil, false
	}
}

func toFloat64(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return f, true
		}
		return 0, false
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return f, true
		}
		return 0, false
	default:
		return 0, false
	}
}

// isValidDiskPath checks that a device path is an absolute path with no
// whitespace or shell-dangerous characters.
func isValidDiskPath(p string) bool {
	if len(p) < 2 || len(p) > 256 || p[0] != '/' {
		return false
	}
	for _, r := range p {
		if unicode.IsSpace(r) || containsDangerRune(r) {
			return false
		}
	}
	return true
}

func containsDangerRune(r rune) bool {
	switch r {
	case ';', '|', '&', '>', '<', '`', '$':
		return true
	default:
		return false
	}
}

func isValidDiskType(t string) bool {
	if len(t) == 0 || len(t) > 32 {
		return false
	}
	for _, r := range t {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ',' && r != '-' && r != '+' && r != '/' {
			return false
		}
	}
	return true
}
