package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/lyq1996/diskmon/internal/logx"
	"gopkg.in/yaml.v3"
)

type Auth struct {
	Username     string `yaml:"username"`
	PasswordHash string `yaml:"password_hash"`
}

type WebhookChannelConfig struct {
	URL string `yaml:"url,omitempty" json:"url,omitempty"`
}

type WeComAppChannelConfig struct {
	CorpID  string `yaml:"corp_id,omitempty" json:"corp_id,omitempty"`
	AgentID int    `yaml:"agent_id,omitempty" json:"agent_id,omitempty"`
	Secret  string `yaml:"secret,omitempty" json:"secret,omitempty"`
	ToUser  string `yaml:"to_user,omitempty" json:"to_user,omitempty"`
	ToParty string `yaml:"to_party,omitempty" json:"to_party,omitempty"`
	ToTag   string `yaml:"to_tag,omitempty" json:"to_tag,omitempty"`
	MsgType string `yaml:"msg_type,omitempty" json:"msg_type,omitempty"`
	Safe    int    `yaml:"safe,omitempty" json:"safe,omitempty"`
}

type NotifyChannelConfig struct {
	Webhook  WebhookChannelConfig  `yaml:"webhook,omitempty" json:"webhook,omitempty"`
	WeComApp WeComAppChannelConfig `yaml:"wecom_app,omitempty" json:"wecom_app,omitempty"`
}

type NotifyChannel struct {
	ID      string              `yaml:"id,omitempty" json:"id,omitempty"`
	Name    string              `yaml:"name,omitempty" json:"name,omitempty"`
	Type    string              `yaml:"type,omitempty" json:"type,omitempty"`
	Enabled bool                `yaml:"enabled" json:"enabled"`
	Config  NotifyChannelConfig `yaml:"config,omitempty" json:"config,omitempty"`
}

type Notify struct {
	Channels []NotifyChannel `yaml:"channels,omitempty" json:"channels,omitempty"`
}

const (
	SmartReportModeInterval = "interval"
	SmartReportModeCron     = "cron"
	DefaultSmartReportCron  = "0 9 * * *"
)

type SmartReportConfig struct {
	Enabled        bool   `yaml:"enabled" json:"enabled"`
	Mode           string `yaml:"mode" json:"mode"`
	Interval       int    `yaml:"interval" json:"interval"`
	CronExpr       string `yaml:"cron_expr,omitempty" json:"cron_expr,omitempty"`
	IncludeHealthy bool   `yaml:"include_healthy" json:"include_healthy"`
	SendOnStartup  bool   `yaml:"send_on_startup" json:"send_on_startup"`
}

type Logging struct {
	Level string `yaml:"level,omitempty" json:"level,omitempty"`
	Path  string `yaml:"path,omitempty" json:"path,omitempty"`
}

// DiskEntry represents a monitored disk with its path and smartctl device type.
type DiskEntry struct {
	Path string `yaml:"path"`
	Type string `yaml:"type,omitempty"`
}

type Config struct {
	mu             sync.RWMutex      `yaml:"-"`
	Port           int               `yaml:"port"`
	Host           string            `yaml:"host"`
	Interval       int               `yaml:"interval"`
	Disks          []DiskEntry       `yaml:"disks"`
	DBPath         string            `yaml:"db_path"`
	Auth           Auth              `yaml:"auth"`
	RetentionCount int               `yaml:"retention_count"`
	Logging        Logging           `yaml:"logging,omitempty"`
	Notify         Notify            `yaml:"notify,omitempty"`
	SmartReport    SmartReportConfig `yaml:"smart_report" json:"smart_report"`
	filePath       string            `yaml:"-"`
}

func Load(path string) (*Config, error) {
	cfg := &Config{
		Port:           8080,
		Interval:       3600,
		DBPath:         "diskmon.db",
		RetentionCount: 500,
		SmartReport: SmartReportConfig{
			Enabled:        false,
			Mode:           SmartReportModeInterval,
			Interval:       86400,
			CronExpr:       DefaultSmartReportCron,
			IncludeHealthy: true,
			SendOnStartup:  false,
		},
		Logging: Logging{
			Level: "info",
			Path:  "diskmon.log",
		},
		filePath: path,
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			logx.Warnf("config: file not found, using defaults path=%s", path)
			return cfg, nil
		}
		logx.Errorf("config: read failed path=%s err=%v", path, err)
		return nil, err
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		logx.Errorf("config: unmarshal failed path=%s err=%v", path, err)
		return nil, err
	}
	if cfg.Logging.Level == "" {
		cfg.Logging.Level = "info"
	}
	if cfg.Logging.Path == "" {
		cfg.Logging.Path = "diskmon.log"
	}
	cfg.SmartReport = normalizeSmartReportConfig(cfg.SmartReport)
	cfg.filePath = path
	if err := cfg.validateAuth(); err != nil {
		logx.Errorf("config: auth validation failed path=%s err=%v", path, err)
		return nil, fmt.Errorf("invalid auth config in %s: %w", path, err)
	}
	logx.Infof("config: loaded path=%s disks=%d interval=%d host=%s port=%d retention=%d log_level=%s log_path=%s", path, len(cfg.Disks), cfg.Interval, cfg.Host, cfg.Port, cfg.RetentionCount, cfg.Logging.Level, cfg.Logging.Path)
	return cfg, nil
}

// ValidateAuth returns an error if the auth section is missing or unusable.
// It is called at load time (when a config file exists) and at startup so that
// a missing password_hash produces a clear error instead of a silent login
// failure.
func (c *Config) ValidateAuth() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.validateAuth()
}

func (c *Config) validateAuth() error {
	if c.Auth.Username == "" {
		return errors.New("auth.username is empty")
	}
	if c.Auth.PasswordHash == "" {
		return errors.New("auth.password_hash is empty; generate one with: htpasswd -bnBC 10 '' <password> | tr -d ':\\n'")
	}
	return nil
}

// Save atomically writes the current configuration to disk by writing to a
// temporary file in the same directory and then renaming it, so a crash
// mid-write cannot corrupt the existing file.
func (c *Config) Save() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	logx.Debugf("config: save start path=%s", c.filePath)
	data, err := yaml.Marshal(c)
	if err != nil {
		logx.Errorf("config: marshal failed path=%s err=%v", c.filePath, err)
		return err
	}
	dir := filepath.Dir(c.filePath)
	tmp, err := os.CreateTemp(dir, ".diskmon-cfg-*.tmp")
	if err != nil {
		logx.Errorf("config: create temp file failed dir=%s err=%v", dir, err)
		return fmt.Errorf("create temp config file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write temp config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp config file: %w", err)
	}
	if err := os.Chmod(tmpName, 0600); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("chmod temp config file: %w", err)
	}
	if err := os.Rename(tmpName, c.filePath); err != nil {
		if isRenameBlockedByMount(err) {
			logx.Warnf("config: rename blocked by mount path=%s err=%v fallback=direct_write", c.filePath, err)
			if writeErr := writeConfigDirect(c.filePath, data); writeErr != nil {
				os.Remove(tmpName)
				return fmt.Errorf("rename temp config file: %w; fallback direct write: %v", err, writeErr)
			}
			os.Remove(tmpName)
			logx.Infof("config: save done path=%s bytes=%d mode=direct", c.filePath, len(data))
			return nil
		}
		os.Remove(tmpName)
		return fmt.Errorf("rename temp config file: %w", err)
	}
	logx.Infof("config: save done path=%s bytes=%d", c.filePath, len(data))
	return nil
}

func isRenameBlockedByMount(err error) bool {
	return errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.EPERM)
}

func writeConfigDirect(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("open config file: %w", err)
	}
	defer f.Close()

	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync config file: %w", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		return fmt.Errorf("chmod config file: %w", err)
	}
	return nil
}

func (c *Config) GetLogLevel() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.Logging.Level == "" {
		return "info"
	}
	return c.Logging.Level
}

func (c *Config) SetLogLevel(level string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Logging.Level = level
}

func (c *Config) GetLogPath() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.Logging.Path == "" {
		return "diskmon.log"
	}
	return c.Logging.Path
}

func (c *Config) SetLogPath(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Logging.Path = path
}

func (c *Config) GetDiskEntries() []DiskEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := make([]DiskEntry, len(c.Disks))
	copy(result, c.Disks)
	return result
}

func (c *Config) SetDiskEntries(disks []DiskEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Disks = make([]DiskEntry, len(disks))
	copy(c.Disks, disks)
}

func (c *Config) GetInterval() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Interval
}

func (c *Config) SetInterval(interval int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Interval = interval
}

func (c *Config) GetAuth() Auth {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Auth
}

func (c *Config) SetAuth(auth Auth) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Auth = auth
}

func (c *Config) GetPort() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Port
}

func (c *Config) SetPort(port int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Port = port
}

func (c *Config) GetHost() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Host
}

func (c *Config) SetHost(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Host = host
}

func (c *Config) GetRetentionCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.RetentionCount <= 0 {
		return 500
	}
	return c.RetentionCount
}

func (c *Config) SetRetentionCount(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.RetentionCount = n
}

func (c *Config) GetNotify() Notify {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Notify
}

func (c *Config) SetNotify(n Notify) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Notify = n
}

func (c *Config) GetSmartReport() SmartReportConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return normalizeSmartReportConfig(c.SmartReport)
}

func (c *Config) SetSmartReport(r SmartReportConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.SmartReport = normalizeSmartReportConfig(r)
}

func normalizeSmartReportConfig(r SmartReportConfig) SmartReportConfig {
	mode := strings.ToLower(strings.TrimSpace(r.Mode))
	if mode == "" {
		mode = SmartReportModeInterval
	}
	if mode != SmartReportModeInterval && mode != SmartReportModeCron {
		mode = SmartReportModeInterval
	}
	r.Mode = mode
	if r.Interval <= 0 {
		r.Interval = 86400
	}
	r.CronExpr = strings.TrimSpace(r.CronExpr)
	if r.CronExpr == "" {
		r.CronExpr = DefaultSmartReportCron
	}
	return r
}
