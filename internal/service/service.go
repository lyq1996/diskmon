package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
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
