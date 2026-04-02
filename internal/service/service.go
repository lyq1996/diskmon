package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/crypto/bcrypt"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
)

type ConfigStore interface {
	GetAuth() config.Auth
	SetAuth(config.Auth)
	GetDiskEntries() []config.DiskEntry
	SetDiskEntries([]config.DiskEntry)
	GetInterval() int
	GetPort() int
	GetRetentionCount() int
	GetNotify() config.Notify
	SetInterval(int)
	SetPort(int)
	SetRetentionCount(int)
	SetNotify(config.Notify)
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

type Service struct {
	cfg       ConfigStore
	db        SmartStore
	collector Collector
}

func New(cfg ConfigStore, database SmartStore, collector Collector) *Service {
	return &Service{
		cfg:       cfg,
		db:        database,
		collector: collector,
	}
}

type SettingsRequest struct {
	Disks           []config.DiskEntry `json:"disks"`
	Interval        int                `json:"interval"`
	Port            int                `json:"port"`
	RetentionCount  int                `json:"retention_count"`
	WebhookURL      string             `json:"webhook_url"`
	Username        string             `json:"username"`
	CurrentPassword string             `json:"current_password"`
	NewPassword     string             `json:"new_password"`
}

func DecodeSettingsRequest(data []byte) (SettingsRequest, error) {
	var req SettingsRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return SettingsRequest{}, err
	}
	if err := dec.Decode(&struct{}{}); err == nil {
		return SettingsRequest{}, errors.New("invalid JSON")
	} else if err != io.EOF {
		return SettingsRequest{}, err
	}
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
	ID          int64
	CollectedAt string
}

type SmartTrendPoint struct {
	CollectedAt string
	Value       float64
}

type SmartTrendResult struct {
	Points          []SmartTrendPoint
	TotalRecords    int
	MatchedRecords  int
	NonNumericCount int
}

func (s *Service) UpdateSettings(req SettingsRequest) (*UpdateSettingsResult, *ServiceError) {
	newInterval := req.Interval
	if newInterval == 0 {
		newInterval = s.cfg.GetInterval()
	}
	newPort := req.Port
	if newPort == 0 {
		newPort = s.cfg.GetPort()
	}
	newRetention := req.RetentionCount
	if newRetention == 0 {
		newRetention = s.cfg.GetRetentionCount()
	}
	newWebhookURL := req.WebhookURL
	if req.WebhookURL == "" {
		newWebhookURL = s.cfg.GetNotify().WebhookURL
	}

	if newInterval < 60 || newInterval > 365*24*3600 {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "interval must be between 60 and 31536000 seconds", HTTPStatus: 400}
	}
	if newRetention < 10 || newRetention > 100000 {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "retention_count must be between 10 and 100000", HTTPStatus: 400}
	}
	if newPort < 1 || newPort > 65535 {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "port must be between 1 and 65535", HTTPStatus: 400}
	}
	for _, d := range req.Disks {
		if !isValidDiskPath(d.Path) {
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("invalid disk path: %q", d.Path), HTTPStatus: 400}
		}
		if d.Type != "" && !isValidDiskType(d.Type) {
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("invalid disk type: %q", d.Type), HTTPStatus: 400}
		}
	}
	if newWebhookURL != "" {
		u, err := url.ParseRequestURI(newWebhookURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "webhook_url must be a valid http/https URL", HTTPStatus: 400}
		}
	}

	sessionInvalidated := false
	if req.CurrentPassword != "" {
		auth := s.cfg.GetAuth()
		if bcrypt.CompareHashAndPassword([]byte(auth.PasswordHash), []byte(req.CurrentPassword)) != nil {
			return nil, &ServiceError{Code: "UNAUTHENTICATED", Message: "current password is incorrect", HTTPStatus: 401}
		}
		newUsername := req.Username
		if newUsername == "" {
			newUsername = auth.Username
		}
		if len(newUsername) < 1 || len(newUsername) > 64 {
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "username must be between 1 and 64 characters", HTTPStatus: 400}
		}
		for _, ch := range newUsername {
			if unicode.IsControl(ch) {
				return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "username contains invalid characters", HTTPStatus: 400}
			}
		}
		newAuth := auth
		newAuth.Username = newUsername
		if req.NewPassword != "" {
			if len(req.NewPassword) < 8 {
				return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "new password must be at least 8 characters", HTTPStatus: 400}
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
			if err != nil {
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
	s.cfg.SetRetentionCount(newRetention)
	s.cfg.SetNotify(config.Notify{WebhookURL: newWebhookURL})

	if err := s.cfg.Save(); err != nil {
		return nil, &ServiceError{Code: "INTERNAL", Message: "failed to save config", HTTPStatus: 500}
	}
	if newInterval != oldInterval {
		s.collector.Reconfigure()
	}
	for _, e := range newDisks {
		s.collector.CollectDiskAsync(e)
	}
	return &UpdateSettingsResult{SessionInvalidated: sessionInvalidated}, nil
}

func (s *Service) CollectNow() { s.collector.CollectNow() }

func (s *Service) Ping() error { return s.db.Ping() }

func (s *Service) GetSmartHistory(disk string, limit int) ([]SmartRecordMeta, *ServiceError) {
	if strings.TrimSpace(disk) == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk parameter required", HTTPStatus: 400}
	}
	if limit <= 0 {
		limit = 100
	}
	records, err := s.db.GetSmartRecordsMeta(disk, limit)
	if err != nil {
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	out := make([]SmartRecordMeta, 0, len(records))
	for _, rec := range records {
		out = append(out, SmartRecordMeta{
			ID:          rec.ID,
			CollectedAt: rec.CollectedAt.Format("2006-01-02T15:04:05Z07:00"),
		})
	}
	return out, nil
}

func (s *Service) GetSmartRecordRawByID(id int64) (json.RawMessage, *ServiceError) {
	if id <= 0 {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "invalid id", HTTPStatus: 400}
	}
	record, err := s.db.GetSmartRecordByID(id)
	if err != nil {
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	if record == nil {
		return nil, &ServiceError{Code: "NOT_FOUND", Message: "record not found", HTTPStatus: 404}
	}
	return json.RawMessage(record.RawJSON), nil
}

func (s *Service) GetLatestSmartRecordRaw(disk string) (json.RawMessage, *ServiceError) {
	if strings.TrimSpace(disk) == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk not specified", HTTPStatus: 400}
	}
	record, err := s.db.GetLatestSmartRecord(disk)
	if err != nil {
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	if record == nil {
		return nil, &ServiceError{Code: "NOT_FOUND", Message: "no data", HTTPStatus: 404}
	}
	return json.RawMessage(record.RawJSON), nil
}

func (s *Service) GetSmartTrend(disk, path string, limit int) (*SmartTrendResult, *ServiceError) {
	if strings.TrimSpace(disk) == "" || strings.TrimSpace(path) == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk and path parameters required", HTTPStatus: 400}
	}
	if limit <= 0 {
		limit = 100
	}
	records, err := s.db.GetSmartRecords(disk, limit)
	if err != nil {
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
	return &SmartTrendResult{
		Points:          points,
		TotalRecords:    len(records),
		MatchedRecords:  len(points),
		NonNumericCount: nonNumeric,
	}, nil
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
