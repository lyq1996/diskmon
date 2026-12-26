package service

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/notify"
	"github.com/lyq1996/diskmon/internal/report"
)

var dummyBcryptHash = []byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy")

type SettingsRequest struct {
	Disks             []config.DiskEntry        `json:"disks"`
	Interval          int                       `json:"interval"`
	Port              int                       `json:"port"`
	Host              *string                   `json:"host"`
	LoggingPath       *string                   `json:"logging_path"`
	LoggingLevel      *string                   `json:"logging_level"`
	RetentionCount    int                       `json:"retention_count"`
	NotifyChannels    []config.NotifyChannel    `json:"notify_channels"`
	SmartReport       *config.SmartReportConfig `json:"smart_report"`
	Alerts            *config.AlertConfig       `json:"alerts"`
	Metrics           *config.MetricsConfig     `json:"metrics"`
	ClearMetricsToken bool                      `json:"clear_metrics_token"`
	TrustedProxies    []string                  `json:"trusted_proxies"`
	Username          string                    `json:"username"`
	CurrentPassword   string                    `json:"current_password"`
	NewPassword       string                    `json:"new_password"`
}

type UpdateSettingsResult struct {
	SessionInvalidated bool
}

type NotifyChannelView struct {
	config.NotifyChannel
	SecretConfigured bool
}

type SettingsView struct {
	Disks                  []config.DiskEntry
	Interval               int
	Port                   int
	Host                   string
	LogPath                string
	LogLevel               string
	SmartReport            config.SmartReportConfig
	Alerts                 config.AlertConfig
	Metrics                config.MetricsConfig
	MetricsTokenConfigured bool
	TrustedProxiesText     string
	ServerTimezone         string
	Username               string
	RetentionCount         int
	NotifyChannels         []NotifyChannelView
	MultiDiskPrefixes      string
}

func DecodeSettingsRequest(data []byte) (SettingsRequest, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return SettingsRequest{}, errors.New("JSON object required")
	}
	var req SettingsRequest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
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

func (s *Service) Authenticate(username, password string) bool {
	auth := s.cfg.GetAuth()
	userOK := subtle.ConstantTimeCompare([]byte(username), []byte(auth.Username)) == 1
	hash := []byte(auth.PasswordHash)
	if !userOK || len(hash) == 0 {
		hash = dummyBcryptHash
	}
	passErr := bcrypt.CompareHashAndPassword(hash, []byte(password))
	return userOK && passErr == nil
}

func (s *Service) GetSettingsView() SettingsView {
	channels := s.cfg.GetNotify().Channels
	views := make([]NotifyChannelView, 0, len(channels))
	for _, ch := range channels {
		sanitized, hasSecret := maskChannelSecrets(ch)
		views = append(views, NotifyChannelView{
			NotifyChannel:    sanitized,
			SecretConfigured: hasSecret,
		})
	}
	logLevel := config.DefaultLogLevel
	alerts := config.DefaultAlertConfig()
	metrics := config.MetricsConfig{Enabled: true}
	var proxies []string
	if ext, ok := s.cfg.(extendedConfigStore); ok {
		logLevel = ext.GetLogLevel()
		alerts = ext.GetAlerts()
		metrics = ext.GetMetrics()
		proxies = ext.GetTrustedProxies()
	}
	metricsTokenConfigured := strings.TrimSpace(metrics.Token) != ""
	metrics.Token = ""

	return SettingsView{
		Disks:                  s.cfg.GetDiskEntries(),
		Interval:               s.cfg.GetInterval(),
		Port:                   s.cfg.GetPort(),
		Host:                   s.cfg.GetHost(),
		LogPath:                s.cfg.GetLogPath(),
		LogLevel:               logLevel,
		SmartReport:            s.cfg.GetSmartReport(),
		Alerts:                 alerts,
		Metrics:                metrics,
		MetricsTokenConfigured: metricsTokenConfigured,
		TrustedProxiesText:     strings.Join(proxies, ", "),
		ServerTimezone:         currentServerTimezone(),
		Username:               s.cfg.GetAuth().Username,
		RetentionCount:         s.cfg.GetRetentionCount(),
		NotifyChannels:         views,
		MultiDiskPrefixes:      strings.Join(config.MultiDiskControllerPrefixes(), "|"),
	}
}

func currentServerTimezone() string {
	name, offset := time.Now().Zone()
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	hours := offset / 3600
	mins := (offset % 3600) / 60
	return fmt.Sprintf("%s (UTC%s%02d:%02d)", name, sign, hours, mins)
}

func stripInactiveChannelConfigs(ch config.NotifyChannel) config.NotifyChannel {
	clean := config.NotifyChannel{
		ID:          strings.TrimSpace(ch.ID),
		Name:        strings.TrimSpace(ch.Name),
		Type:        strings.ToLower(strings.TrimSpace(ch.Type)),
		Enabled:     ch.Enabled,
		ClearSecret: ch.ClearSecret,
	}
	switch clean.Type {
	case "webhook":
		clean.Config.Webhook = ch.Config.Webhook
	case "wecom_app":
		clean.Config.WeComApp = ch.Config.WeComApp
	case "telegram":
		clean.Config.Telegram = ch.Config.Telegram
	case "smtp":
		clean.Config.SMTP = ch.Config.SMTP
	case "dingtalk":
		clean.Config.DingTalk = ch.Config.DingTalk
	case "feishu":
		clean.Config.Feishu = ch.Config.Feishu
	case "bark":
		clean.Config.Bark = ch.Config.Bark
	}
	return clean
}

func maskChannelSecrets(ch config.NotifyChannel) (config.NotifyChannel, bool) {
	sanitized := stripInactiveChannelConfigs(ch)
	sanitized.ClearSecret = false
	hasSecret := false
	switch sanitized.Type {
	case "wecom_app":
		hasSecret = strings.TrimSpace(sanitized.Config.WeComApp.Secret) != ""
		sanitized.Config.WeComApp.Secret = ""
	case "telegram":
		hasSecret = strings.TrimSpace(sanitized.Config.Telegram.BotToken) != ""
		sanitized.Config.Telegram.BotToken = ""
	case "smtp":
		hasSecret = strings.TrimSpace(sanitized.Config.SMTP.Password) != ""
		sanitized.Config.SMTP.Password = ""
	case "dingtalk":
		hasSecret = strings.TrimSpace(sanitized.Config.DingTalk.Secret) != ""
		sanitized.Config.DingTalk.Secret = ""
	case "feishu":
		hasSecret = strings.TrimSpace(sanitized.Config.Feishu.Secret) != ""
		sanitized.Config.Feishu.Secret = ""
	case "bark":
		hasSecret = strings.TrimSpace(sanitized.Config.Bark.DeviceKey) != ""
		sanitized.Config.Bark.DeviceKey = ""
	}
	return sanitized, hasSecret
}

func (s *Service) UpdateSettings(req SettingsRequest) (*UpdateSettingsResult, *ServiceError) {
	return s.UpdateSettingsWithHook(req, nil)
}

func (s *Service) UpdateSettingsWithHook(req SettingsRequest, onSessionInvalidate func()) (*UpdateSettingsResult, *ServiceError) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()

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
		newHost = strings.TrimSpace(*req.Host)
	}
	newRetention := req.RetentionCount
	if newRetention == 0 {
		newRetention = s.cfg.GetRetentionCount()
	}
	newLogPath := s.cfg.GetLogPath()
	if req.LoggingPath != nil {
		newLogPath = strings.TrimSpace(*req.LoggingPath)
	}

	ext, hasExt := s.cfg.(extendedConfigStore)
	oldLogLevel := config.DefaultLogLevel
	newAlerts := config.DefaultAlertConfig()
	newMetrics := config.MetricsConfig{Enabled: true}
	var newProxies []string
	if hasExt {
		oldLogLevel = ext.GetLogLevel()
		newAlerts = ext.GetAlerts()
		newMetrics = ext.GetMetrics()
		newProxies = ext.GetTrustedProxies()
	}
	newLogLevel := oldLogLevel
	if req.LoggingLevel != nil {
		newLogLevel = strings.ToLower(strings.TrimSpace(*req.LoggingLevel))
		if _, err := logx.ParseLevel(newLogLevel); err != nil {
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "logging_level must be debug, info, warn, or error", HTTPStatus: 400}
		}
	}
	if req.Alerts != nil {
		var err *ServiceError
		newAlerts, err = validateAlertConfig(*req.Alerts)
		if err != nil {
			return nil, err
		}
	}
	if req.Metrics != nil {
		preservedToken := newMetrics.Token
		incomingToken := strings.TrimSpace(req.Metrics.Token)
		if req.ClearMetricsToken && incomingToken != "" {
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "cannot set and clear metrics token at the same time", HTTPStatus: 400}
		}
		newMetrics = *req.Metrics
		newMetrics.Token = incomingToken
		if req.ClearMetricsToken {
			newMetrics.Token = ""
		} else if newMetrics.Token == "" {
			newMetrics.Token = preservedToken
		}
	} else if req.ClearMetricsToken {
		newMetrics.Token = ""
	}
	if req.TrustedProxies != nil {
		cleaned, err := normalizeAndValidateTrustedProxies(req.TrustedProxies)
		if err != nil {
			return nil, err
		}
		newProxies = cleaned
	}

	existingNotify := s.cfg.GetNotify()
	newNotify := existingNotify
	if req.NotifyChannels != nil {
		if err := validateChannelIDs(req.NotifyChannels); err != nil {
			return nil, err
		}
		newNotify.Channels = mergePreservedChannelSecrets(req.NotifyChannels, existingNotify.Channels)
	}
	newSmartReport := s.cfg.GetSmartReport()
	if req.SmartReport != nil {
		newSmartReport = *req.SmartReport
	}

	if svcErr := validateCoreSettings(newInterval, newRetention, newPort, newHost, newLogPath); svcErr != nil {
		return nil, svcErr
	}
	var svcErr *ServiceError
	newSmartReport, svcErr = validateSmartReportSettings(newSmartReport)
	if svcErr != nil {
		return nil, svcErr
	}

	var normalizedDisks []config.DiskEntry
	if req.Disks != nil {
		normalizedDisks, svcErr = normalizeAndValidateDisks(req.Disks)
		if svcErr != nil {
			return nil, svcErr
		}
	}

	if err := notify.ValidateChannels(newNotify.Channels); err != nil {
		logx.Warnf("service: UpdateSettings notify validation failed err=%s", notify.SanitizeTextForLog(err.Error()))
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: notify.SanitizeTextForLog(err.Error()), HTTPStatus: 400}
	}

	newAuth, authChanged, sessionInvalidated, svcErr := s.prepareAuthUpdate(req)
	if svcErr != nil {
		return nil, svcErr
	}

	rollback := s.captureRollback()

	oldInterval := s.cfg.GetInterval()
	oldSmartReport := s.cfg.GetSmartReport()
	var disksToCollect []config.DiskEntry
	if req.Disks != nil {
		oldMap := make(map[string]config.DiskEntry)
		for _, e := range s.cfg.GetDiskEntries() {
			oldMap[e.StorageKey()] = e
		}
		for _, e := range normalizedDisks {
			prev, existed := oldMap[e.StorageKey()]
			if !existed || prev.Type != e.Type || prev.PowerMode != e.PowerMode {
				disksToCollect = append(disksToCollect, e)
			}
		}
		s.cfg.SetDiskEntries(normalizedDisks)
	}
	if authChanged {
		s.cfg.SetAuth(newAuth)
	}
	s.cfg.SetInterval(newInterval)
	s.cfg.SetPort(newPort)
	s.cfg.SetHost(newHost)
	s.cfg.SetLogPath(newLogPath)
	s.cfg.SetRetentionCount(newRetention)
	s.cfg.SetNotify(newNotify)
	s.cfg.SetSmartReport(newSmartReport)
	if hasExt {
		ext.SetLogLevel(newLogLevel)
		ext.SetAlerts(newAlerts)
		ext.SetMetrics(newMetrics)
		ext.SetTrustedProxies(newProxies)
	}

	if err := s.cfg.Save(); err != nil {
		rollback()
		logx.Errorf("service: UpdateSettings save failed (rolled back) err=%v", err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "failed to save config", HTTPStatus: 500}
	}
	if sessionInvalidated && onSessionInvalidate != nil {
		onSessionInvalidate()
	}
	if hasExt && newLogLevel != oldLogLevel {
		_ = logx.SetLevel(newLogLevel)
	}
	if newInterval != oldInterval {
		s.collector.Reconfigure()
	}
	if newSmartReport != oldSmartReport {
		s.reporter.Reconfigure()
	}
	for _, e := range disksToCollect {
		s.collector.CollectDiskAsync(e)
	}
	logx.Infof("service: UpdateSettings done session_invalidated=%v collect_disks=%d interval_changed=%v smart_report_changed=%v", sessionInvalidated, len(disksToCollect), newInterval != oldInterval, newSmartReport != oldSmartReport)
	return &UpdateSettingsResult{SessionInvalidated: sessionInvalidated}, nil
}

func (s *Service) captureRollback() func() {
	if rs, ok := s.cfg.(rollbackConfigStore); ok {
		snap := rs.Snapshot()
		return func() { rs.Restore(snap) }
	}
	prevAuth := s.cfg.GetAuth()
	prevDisks := s.cfg.GetDiskEntries()
	prevInterval := s.cfg.GetInterval()
	prevPort := s.cfg.GetPort()
	prevHost := s.cfg.GetHost()
	prevLogPath := s.cfg.GetLogPath()
	prevRetention := s.cfg.GetRetentionCount()
	prevNotify := s.cfg.GetNotify()
	prevSmartReport := s.cfg.GetSmartReport()
	ext, hasExt := s.cfg.(extendedConfigStore)
	var prevLogLevel string
	var prevAlerts config.AlertConfig
	var prevMetrics config.MetricsConfig
	var prevProxies []string
	if hasExt {
		prevLogLevel = ext.GetLogLevel()
		prevAlerts = ext.GetAlerts()
		prevMetrics = ext.GetMetrics()
		prevProxies = ext.GetTrustedProxies()
	}
	return func() {
		s.cfg.SetAuth(prevAuth)
		s.cfg.SetDiskEntries(prevDisks)
		s.cfg.SetInterval(prevInterval)
		s.cfg.SetPort(prevPort)
		s.cfg.SetHost(prevHost)
		s.cfg.SetLogPath(prevLogPath)
		s.cfg.SetRetentionCount(prevRetention)
		s.cfg.SetNotify(prevNotify)
		s.cfg.SetSmartReport(prevSmartReport)
		if hasExt {
			ext.SetLogLevel(prevLogLevel)
			ext.SetAlerts(prevAlerts)
			ext.SetMetrics(prevMetrics)
			ext.SetTrustedProxies(prevProxies)
		}
	}
}

func (s *Service) prepareAuthUpdate(req SettingsRequest) (config.Auth, bool, bool, *ServiceError) {
	auth := s.cfg.GetAuth()
	trimmedUser := strings.TrimSpace(req.Username)
	wantsUserChange := trimmedUser != "" && trimmedUser != auth.Username
	wantsPassChange := req.NewPassword != ""
	if req.CurrentPassword == "" {
		if wantsUserChange || wantsPassChange {
			return config.Auth{}, false, false, &ServiceError{Code: "INVALID_ARGUMENT", Message: "current password is required to change username or password", HTTPStatus: 400}
		}
		return config.Auth{}, false, false, nil
	}
	if bcrypt.CompareHashAndPassword([]byte(auth.PasswordHash), []byte(req.CurrentPassword)) != nil {
		logx.Warnf("service: UpdateSettings current password mismatch user=%q", auth.Username)
		return config.Auth{}, false, false, &ServiceError{Code: "INVALID_PASSWORD", Message: "current password is incorrect", HTTPStatus: 401}
	}
	newUsername := trimmedUser
	if newUsername == "" {
		newUsername = auth.Username
	}
	if len(newUsername) < 1 || len(newUsername) > 64 {
		logx.Warnf("service: UpdateSettings invalid username length=%d", len(newUsername))
		return config.Auth{}, false, false, &ServiceError{Code: "INVALID_ARGUMENT", Message: "username must be between 1 and 64 characters", HTTPStatus: 400}
	}
	for _, ch := range newUsername {
		if unicode.IsControl(ch) {
			logx.Warnf("service: UpdateSettings invalid username contains control characters")
			return config.Auth{}, false, false, &ServiceError{Code: "INVALID_ARGUMENT", Message: "username contains invalid characters", HTTPStatus: 400}
		}
	}
	newAuth := auth
	newAuth.Username = newUsername
	sessionInvalidated := false
	if req.NewPassword != "" {
		if len(req.NewPassword) < 6 {
			logx.Warnf("service: UpdateSettings invalid new password length=%d", len(req.NewPassword))
			return config.Auth{}, false, false, &ServiceError{Code: "INVALID_ARGUMENT", Message: "new password must be at least 6 characters", HTTPStatus: 400}
		}
		if len([]byte(req.NewPassword)) > 72 {
			return config.Auth{}, false, false, &ServiceError{Code: "INVALID_ARGUMENT", Message: "new password must be at most 72 bytes", HTTPStatus: 400}
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
		if err != nil {
			logx.Errorf("service: UpdateSettings password hash failed err=%v", err)
			return config.Auth{}, false, false, &ServiceError{Code: "INTERNAL", Message: "internal server error", HTTPStatus: 500}
		}
		newAuth.PasswordHash = string(hash)
		sessionInvalidated = true
	} else if newAuth.Username != auth.Username {
		sessionInvalidated = true
	}
	return newAuth, true, sessionInvalidated, nil
}

func validateCoreSettings(interval, retention, port int, host, logPath string) *ServiceError {
	if interval < config.MinCollectInterval || interval > 365*24*3600 {
		logx.Warnf("service: UpdateSettings invalid interval=%d", interval)
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "interval must be between 60 and 31536000 seconds", HTTPStatus: 400}
	}
	if retention < 10 || retention > 100000 {
		logx.Warnf("service: UpdateSettings invalid retention_count=%d", retention)
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "retention_count must be between 10 and 100000", HTTPStatus: 400}
	}
	if port < 1 || port > 65535 {
		logx.Warnf("service: UpdateSettings invalid port=%d", port)
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "port must be between 1 and 65535", HTTPStatus: 400}
	}
	if !isValidHost(host) {
		logx.Warnf("service: UpdateSettings invalid host=%q", host)
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "host must be empty, an IP address, or a valid hostname", HTTPStatus: 400}
	}
	if !isValidLogPath(logPath) {
		logx.Warnf("service: UpdateSettings invalid logging_path=%q", logPath)
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "logging_path is invalid", HTTPStatus: 400}
	}
	return nil
}

func isValidLogPath(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" || len(trimmed) > 512 || strings.Contains(trimmed, "..") {
		return false
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validateAlertConfig(a config.AlertConfig) (config.AlertConfig, *ServiceError) {
	if a.TempWarnC < 20 || a.TempWarnC > 120 {
		return a, &ServiceError{Code: "INVALID_ARGUMENT", Message: "alerts.temp_warn_c must be between 20 and 120", HTTPStatus: 400}
	}
	if a.TempCritC < a.TempWarnC || a.TempCritC > 130 {
		return a, &ServiceError{Code: "INVALID_ARGUMENT", Message: "alerts.temp_crit_c must be >= temp_warn_c and <= 130", HTTPStatus: 400}
	}
	if a.NVMeTempWarnC < 20 || a.NVMeTempWarnC > 120 {
		return a, &ServiceError{Code: "INVALID_ARGUMENT", Message: "alerts.nvme_temp_warn_c must be between 20 and 120", HTTPStatus: 400}
	}
	if a.NVMeTempCritC < a.NVMeTempWarnC || a.NVMeTempCritC > 130 {
		return a, &ServiceError{Code: "INVALID_ARGUMENT", Message: "alerts.nvme_temp_crit_c must be >= nvme_temp_warn_c and <= 130", HTTPStatus: 400}
	}
	if a.NVMeWearWarnPct < 1 || a.NVMeWearWarnPct > 100 {
		return a, &ServiceError{Code: "INVALID_ARGUMENT", Message: "alerts.nvme_wear_warn_pct must be between 1 and 100", HTTPStatus: 400}
	}
	if a.CollectFailThreshold < 1 || a.CollectFailThreshold > 100 {
		return a, &ServiceError{Code: "INVALID_ARGUMENT", Message: "alerts.collect_fail_threshold must be between 1 and 100", HTTPStatus: 400}
	}
	if a.CooldownMinutes < 1 || a.CooldownMinutes > 10080 {
		return a, &ServiceError{Code: "INVALID_ARGUMENT", Message: "alerts.cooldown_minutes must be between 1 and 10080", HTTPStatus: 400}
	}
	return config.NormalizeAlertConfig(a), nil
}

func normalizeAndValidateTrustedProxies(raw []string) ([]string, *ServiceError) {
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "/") {
			if _, _, err := net.ParseCIDR(trimmed); err != nil {
				return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("invalid trusted proxy CIDR: %q", trimmed), HTTPStatus: 400}
			}
		} else {
			if net.ParseIP(trimmed) == nil {
				return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("invalid trusted proxy IP: %q", trimmed), HTTPStatus: 400}
			}
		}
		out = append(out, trimmed)
	}
	return out, nil
}

func validateSmartReportSettings(r config.SmartReportConfig) (config.SmartReportConfig, *ServiceError) {
	r.Mode = strings.ToLower(strings.TrimSpace(r.Mode))
	if r.Mode == "" {
		r.Mode = config.SmartReportModeInterval
	}
	if r.Mode != config.SmartReportModeInterval && r.Mode != config.SmartReportModeCron {
		logx.Warnf("service: UpdateSettings invalid smart_report.mode=%q", r.Mode)
		return r, &ServiceError{Code: "INVALID_ARGUMENT", Message: "smart_report.mode must be interval or cron", HTTPStatus: 400}
	}
	if r.Mode == config.SmartReportModeInterval {
		if r.Interval < config.MinReportInterval || r.Interval > 365*24*3600 {
			logx.Warnf("service: UpdateSettings invalid smart_report.interval=%d", r.Interval)
			return r, &ServiceError{Code: "INVALID_ARGUMENT", Message: "smart_report.interval must be between 300 and 31536000 seconds", HTTPStatus: 400}
		}
	} else if r.Interval != 0 && (r.Interval < config.MinReportInterval || r.Interval > 365*24*3600) {
		return r, &ServiceError{Code: "INVALID_ARGUMENT", Message: "smart_report.interval must be between 300 and 31536000 seconds", HTTPStatus: 400}
	}
	if r.Mode == config.SmartReportModeCron {
		r.CronExpr = strings.TrimSpace(r.CronExpr)
		if r.CronExpr == "" {
			logx.Warnf("service: UpdateSettings invalid smart_report.cron_expr empty")
			return r, &ServiceError{Code: "INVALID_ARGUMENT", Message: "smart_report.cron_expr is required when mode=cron", HTTPStatus: 400}
		}
		if err := report.ValidateCronExpr(r.CronExpr); err != nil {
			logx.Warnf("service: UpdateSettings invalid smart_report.cron_expr=%q err=%v", r.CronExpr, err)
			return r, &ServiceError{Code: "INVALID_ARGUMENT", Message: err.Error(), HTTPStatus: 400}
		}
	}
	return config.NormalizeSmartReport(r), nil
}

func normalizeAndValidateDisks(disks []config.DiskEntry) ([]config.DiskEntry, *ServiceError) {
	out := make([]config.DiskEntry, 0, len(disks))
	seen := make(map[string]struct{}, len(disks))
	for _, d := range disks {
		entry := config.DiskEntry{
			Path:      strings.TrimSpace(d.Path),
			Type:      strings.TrimSpace(d.Type),
			Label:     strings.TrimSpace(d.Label),
			PowerMode: strings.ToLower(strings.TrimSpace(d.PowerMode)),
		}
		if !isValidDiskPath(entry.Path) {
			logx.Warnf("service: UpdateSettings invalid disk path=%q", entry.Path)
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("invalid disk path: %q", entry.Path), HTTPStatus: 400}
		}
		if entry.Type != "" && !isValidDiskType(entry.Type) {
			logx.Warnf("service: UpdateSettings invalid disk type=%q path=%q", entry.Type, entry.Path)
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("invalid disk type: %q", entry.Type), HTTPStatus: 400}
		}
		if !isValidDiskLabel(entry.Label) {
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("invalid disk label for %q", entry.Path), HTTPStatus: 400}
		}
		if !isValidPowerMode(entry.PowerMode) {
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("invalid power_mode %q (allowed: standby, idle, sleep)", entry.PowerMode), HTTPStatus: 400}
		}
		key := entry.StorageKey()
		if _, dup := seen[key]; dup {
			logx.Warnf("service: UpdateSettings duplicate disk key=%q", key)
			return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("duplicate disk entry: %q", key), HTTPStatus: 400}
		}
		seen[key] = struct{}{}
		out = append(out, entry)
	}
	return out, nil
}

func validateChannelIDs(channels []config.NotifyChannel) *ServiceError {
	seen := make(map[string]struct{}, len(channels))
	for i, ch := range channels {
		id := strings.TrimSpace(ch.ID)
		if id == "" {
			return &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("channel[%d] id cannot be empty", i), HTTPStatus: 400}
		}
		if _, dup := seen[id]; dup {
			return &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("duplicate notify channel id: %q", id), HTTPStatus: 400}
		}
		seen[id] = struct{}{}
	}
	return nil
}

func effectiveSMTPPort(port int) int {
	if port <= 0 {
		return 587
	}
	return port
}

func canPreserveChannelSecret(incoming, prev config.NotifyChannel) bool {
	if incoming.ClearSecret {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(incoming.Type), strings.TrimSpace(prev.Type)) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(incoming.Type)) {
	case "wecom_app":
		return strings.TrimSpace(incoming.Config.WeComApp.CorpID) == strings.TrimSpace(prev.Config.WeComApp.CorpID) &&
			incoming.Config.WeComApp.AgentID == prev.Config.WeComApp.AgentID
	case "telegram":
		return strings.TrimRight(strings.TrimSpace(incoming.Config.Telegram.APIBase), "/") ==
			strings.TrimRight(strings.TrimSpace(prev.Config.Telegram.APIBase), "/")
	case "smtp":
		return strings.EqualFold(strings.TrimSpace(incoming.Config.SMTP.Host), strings.TrimSpace(prev.Config.SMTP.Host)) &&
			effectiveSMTPPort(incoming.Config.SMTP.Port) == effectiveSMTPPort(prev.Config.SMTP.Port) &&
			strings.TrimSpace(incoming.Config.SMTP.Username) == strings.TrimSpace(prev.Config.SMTP.Username)
	case "dingtalk":
		return strings.TrimSpace(incoming.Config.DingTalk.WebhookURL) == strings.TrimSpace(prev.Config.DingTalk.WebhookURL)
	case "feishu":
		return strings.TrimSpace(incoming.Config.Feishu.WebhookURL) == strings.TrimSpace(prev.Config.Feishu.WebhookURL)
	case "bark":
		return strings.TrimRight(strings.TrimSpace(incoming.Config.Bark.ServerURL), "/") ==
			strings.TrimRight(strings.TrimSpace(prev.Config.Bark.ServerURL), "/")
	default:
		return false
	}
}

func mergePreservedChannelSecrets(incoming, existing []config.NotifyChannel) []config.NotifyChannel {
	savedByID := make(map[string]config.NotifyChannel, len(existing))
	for _, ch := range existing {
		id := strings.TrimSpace(ch.ID)
		if id != "" {
			savedByID[id] = ch
		}
	}
	merged := make([]config.NotifyChannel, len(incoming))
	for i, raw := range incoming {
		ch := stripInactiveChannelConfigs(raw)
		prev, hasPrev := savedByID[ch.ID]
		if hasPrev && canPreserveChannelSecret(ch, prev) {
			switch ch.Type {
			case "wecom_app":
				if strings.TrimSpace(ch.Config.WeComApp.Secret) == "" {
					ch.Config.WeComApp.Secret = prev.Config.WeComApp.Secret
				}
			case "telegram":
				if strings.TrimSpace(ch.Config.Telegram.BotToken) == "" {
					ch.Config.Telegram.BotToken = prev.Config.Telegram.BotToken
				}
			case "smtp":
				if strings.TrimSpace(ch.Config.SMTP.Password) == "" {
					ch.Config.SMTP.Password = prev.Config.SMTP.Password
				}
			case "dingtalk":
				if strings.TrimSpace(ch.Config.DingTalk.Secret) == "" {
					ch.Config.DingTalk.Secret = prev.Config.DingTalk.Secret
				}
			case "feishu":
				if strings.TrimSpace(ch.Config.Feishu.Secret) == "" {
					ch.Config.Feishu.Secret = prev.Config.Feishu.Secret
				}
			case "bark":
				if strings.TrimSpace(ch.Config.Bark.DeviceKey) == "" {
					ch.Config.Bark.DeviceKey = prev.Config.Bark.DeviceKey
				}
			}
		}
		ch.ClearSecret = false
		merged[i] = ch
	}
	return merged
}

func isValidHost(h string) bool {
	if h == "" {
		return true
	}
	if len(h) > 255 {
		return false
	}
	if net.ParseIP(h) != nil {
		return true
	}
	if strings.ContainsAny(h, ":/\\") {
		return false
	}
	for _, r := range h {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '-' {
			return false
		}
	}
	return true
}

func isValidDiskPath(p string) bool {
	if len(p) < 2 || len(p) > 256 || p[0] != '/' {
		return false
	}
	if strings.Contains(p, "..") || strings.Contains(p, "::") {
		return false
	}
	for _, r := range p {
		if unicode.IsSpace(r) || unicode.IsControl(r) || containsDangerRune(r) {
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
	if len(t) == 0 || len(t) > 48 || t[0] == '-' {
		return false
	}
	for _, r := range t {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ',' && r != '-' && r != '+' && r != '/' {
			return false
		}
	}
	return true
}

func isValidDiskLabel(label string) bool {
	if len(label) > 64 {
		return false
	}
	for _, r := range label {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func isValidPowerMode(mode string) bool {
	switch mode {
	case "", "standby", "idle", "sleep":
		return true
	default:
		return false
	}
}
