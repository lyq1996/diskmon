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

type TelegramChannelConfig struct {
	BotToken string `yaml:"bot_token,omitempty" json:"bot_token,omitempty"`
	ChatID   string `yaml:"chat_id,omitempty" json:"chat_id,omitempty"`
	APIBase  string `yaml:"api_base,omitempty" json:"api_base,omitempty"`
}

type SMTPChannelConfig struct {
	Host     string `yaml:"host,omitempty" json:"host,omitempty"`
	Port     int    `yaml:"port,omitempty" json:"port,omitempty"`
	Username string `yaml:"username,omitempty" json:"username,omitempty"`
	Password string `yaml:"password,omitempty" json:"password,omitempty"`
	From     string `yaml:"from,omitempty" json:"from,omitempty"`
	To       string `yaml:"to,omitempty" json:"to,omitempty"`
	UseTLS   bool   `yaml:"use_tls,omitempty" json:"use_tls,omitempty"`
}

type DingTalkChannelConfig struct {
	WebhookURL string `yaml:"webhook_url,omitempty" json:"webhook_url,omitempty"`
	Secret     string `yaml:"secret,omitempty" json:"secret,omitempty"`
}

type FeishuChannelConfig struct {
	WebhookURL string `yaml:"webhook_url,omitempty" json:"webhook_url,omitempty"`
	Secret     string `yaml:"secret,omitempty" json:"secret,omitempty"`
}

type BarkChannelConfig struct {
	ServerURL string `yaml:"server_url,omitempty" json:"server_url,omitempty"`
	DeviceKey string `yaml:"device_key,omitempty" json:"device_key,omitempty"`
	Group     string `yaml:"group,omitempty" json:"group,omitempty"`
}

type NotifyChannelConfig struct {
	Webhook  WebhookChannelConfig  `yaml:"webhook,omitempty" json:"webhook,omitempty"`
	WeComApp WeComAppChannelConfig `yaml:"wecom_app,omitempty" json:"wecom_app,omitempty"`
	Telegram TelegramChannelConfig `yaml:"telegram,omitempty" json:"telegram,omitempty"`
	SMTP     SMTPChannelConfig     `yaml:"smtp,omitempty" json:"smtp,omitempty"`
	DingTalk DingTalkChannelConfig `yaml:"dingtalk,omitempty" json:"dingtalk,omitempty"`
	Feishu   FeishuChannelConfig   `yaml:"feishu,omitempty" json:"feishu,omitempty"`
	Bark     BarkChannelConfig     `yaml:"bark,omitempty" json:"bark,omitempty"`
}

type NotifyChannel struct {
	ID          string              `yaml:"id,omitempty" json:"id,omitempty"`
	Name        string              `yaml:"name,omitempty" json:"name,omitempty"`
	Type        string              `yaml:"type,omitempty" json:"type,omitempty"`
	Enabled     bool                `yaml:"enabled" json:"enabled"`
	ClearSecret bool                `yaml:"-" json:"clear_secret,omitempty"`
	Config      NotifyChannelConfig `yaml:"config,omitempty" json:"config,omitempty"`
}

type Notify struct {
	Channels []NotifyChannel `yaml:"channels,omitempty" json:"channels,omitempty"`
}

const (
	SmartReportModeInterval     = "interval"
	SmartReportModeCron         = "cron"
	DefaultSmartReportCron      = "0 9 * * *"
	DefaultPort                 = 8080
	DefaultInterval             = 3600
	MinCollectInterval          = 60
	MinReportInterval           = 300
	DefaultDBPath               = "diskmon.db"
	DefaultReportInterval       = 86400
	DefaultRetentionCount       = 500
	DefaultLogLevel             = logx.DefaultLevel
	DefaultLogPath              = logx.DefaultLogPath
	DefaultTempWarnC            = 48
	DefaultTempCritC            = 55
	DefaultNVMeTempWarnC        = 65
	DefaultNVMeTempCritC        = 75
	DefaultNVMeWearWarnPct      = 85
	DefaultCollectFailThreshold = 3
	DefaultAlertCooldownMinutes = 60
)

type AlertConfig struct {
	TempWarnC            int  `yaml:"temp_warn_c,omitempty" json:"temp_warn_c,omitempty"`
	TempCritC            int  `yaml:"temp_crit_c,omitempty" json:"temp_crit_c,omitempty"`
	NVMeTempWarnC        int  `yaml:"nvme_temp_warn_c,omitempty" json:"nvme_temp_warn_c,omitempty"`
	NVMeTempCritC        int  `yaml:"nvme_temp_crit_c,omitempty" json:"nvme_temp_crit_c,omitempty"`
	NVMeWearWarnPct      int  `yaml:"nvme_wear_warn_pct,omitempty" json:"nvme_wear_warn_pct,omitempty"`
	AlertOnAttrIncrease  bool `yaml:"alert_on_attr_increase" json:"alert_on_attr_increase"`
	AlertOnCollectFail   bool `yaml:"alert_on_collect_fail" json:"alert_on_collect_fail"`
	CollectFailThreshold int  `yaml:"collect_fail_threshold,omitempty" json:"collect_fail_threshold,omitempty"`
	CooldownMinutes      int  `yaml:"cooldown_minutes,omitempty" json:"cooldown_minutes,omitempty"`
}

type MetricsConfig struct {
	Enabled bool   `yaml:"enabled" json:"enabled"`
	Public  bool   `yaml:"public" json:"public"`
	Token   string `yaml:"token,omitempty" json:"token,omitempty"`
}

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

type DiskEntry struct {
	Path      string `yaml:"path" json:"path"`
	Type      string `yaml:"type,omitempty" json:"type,omitempty"`
	Label     string `yaml:"label,omitempty" json:"label,omitempty"`
	PowerMode string `yaml:"power_mode,omitempty" json:"power_mode,omitempty"`
}

var multiDiskControllerPrefixes = []string{
	"megaraid,",
	"sat+megaraid,",
	"cciss,",
	"sat+cciss,",
	"3ware,",
	"areca,",
	"aacraid,",
	"hpt,",
	"usbjmicron,",
	"jmb39x,",
	"jmb39x-q,",
	"jms56x,",
	"intelliprop,",
}

func MultiDiskControllerPrefixes() []string {
	out := make([]string, len(multiDiskControllerPrefixes))
	copy(out, multiDiskControllerPrefixes)
	return out
}

func IsMultiDiskControllerType(typ string) bool {
	lower := strings.ToLower(strings.TrimSpace(typ))
	for _, p := range multiDiskControllerPrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

func (d DiskEntry) StorageKey() string {
	path := strings.TrimSpace(d.Path)
	typ := strings.ToLower(strings.TrimSpace(d.Type))
	if IsMultiDiskControllerType(typ) {
		return path + "::" + typ
	}
	return path
}

func (d DiskEntry) DisplayName() string {
	key := d.StorageKey()
	label := strings.TrimSpace(d.Label)
	if label != "" {
		return fmt.Sprintf("%s (%s)", label, key)
	}
	return key
}

type Snapshot struct {
	Port           int
	Host           string
	Interval       int
	Disks          []DiskEntry
	Auth           Auth
	RetentionCount int
	Logging        Logging
	Notify         Notify
	SmartReport    SmartReportConfig
	Alerts         AlertConfig
	Metrics        MetricsConfig
	TrustedProxies []string
}

type Config struct {
	mu             sync.RWMutex      `yaml:"-"`
	saveMu         sync.Mutex        `yaml:"-"`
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
	Alerts         AlertConfig       `yaml:"alerts" json:"alerts"`
	Metrics        MetricsConfig     `yaml:"metrics" json:"metrics"`
	TrustedProxies []string          `yaml:"trusted_proxies,omitempty" json:"trusted_proxies,omitempty"`
	filePath       string            `yaml:"-"`
}

func DefaultAlertConfig() AlertConfig {
	return AlertConfig{
		TempWarnC:            DefaultTempWarnC,
		TempCritC:            DefaultTempCritC,
		NVMeTempWarnC:        DefaultNVMeTempWarnC,
		NVMeTempCritC:        DefaultNVMeTempCritC,
		NVMeWearWarnPct:      DefaultNVMeWearWarnPct,
		AlertOnAttrIncrease:  true,
		AlertOnCollectFail:   true,
		CollectFailThreshold: DefaultCollectFailThreshold,
		CooldownMinutes:      DefaultAlertCooldownMinutes,
	}
}

func NormalizeAlertConfig(a AlertConfig) AlertConfig {
	if a.TempWarnC <= 0 {
		a.TempWarnC = DefaultTempWarnC
	}
	if a.TempCritC <= 0 {
		a.TempCritC = DefaultTempCritC
	}
	if a.TempCritC < a.TempWarnC {
		a.TempCritC = a.TempWarnC
	}
	if a.NVMeTempWarnC <= 0 {
		a.NVMeTempWarnC = DefaultNVMeTempWarnC
	}
	if a.NVMeTempCritC <= 0 {
		a.NVMeTempCritC = DefaultNVMeTempCritC
	}
	if a.NVMeTempCritC < a.NVMeTempWarnC {
		a.NVMeTempCritC = a.NVMeTempWarnC
	}
	if a.NVMeWearWarnPct <= 0 || a.NVMeWearWarnPct > 100 {
		a.NVMeWearWarnPct = DefaultNVMeWearWarnPct
	}
	if a.CollectFailThreshold <= 0 {
		a.CollectFailThreshold = DefaultCollectFailThreshold
	}
	if a.CooldownMinutes <= 0 {
		a.CooldownMinutes = DefaultAlertCooldownMinutes
	}
	return a
}

func Load(path string) (*Config, error) {
	cfg := &Config{
		Port:           DefaultPort,
		Interval:       DefaultInterval,
		DBPath:         DefaultDBPath,
		RetentionCount: DefaultRetentionCount,
		SmartReport: SmartReportConfig{
			Enabled:        false,
			Mode:           SmartReportModeInterval,
			Interval:       DefaultReportInterval,
			CronExpr:       DefaultSmartReportCron,
			IncludeHealthy: true,
			SendOnStartup:  false,
		},
		Logging: Logging{
			Level: DefaultLogLevel,
			Path:  DefaultLogPath,
		},
		Alerts: DefaultAlertConfig(),
		Metrics: MetricsConfig{
			Enabled: true,
			Public:  false,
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
	cfg.Host = strings.TrimSpace(cfg.Host)
	if cfg.Port <= 0 || cfg.Port > 65535 {
		cfg.Port = DefaultPort
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	} else if cfg.Interval < MinCollectInterval {
		cfg.Interval = MinCollectInterval
	}
	if cfg.RetentionCount <= 0 {
		cfg.RetentionCount = DefaultRetentionCount
	}
	cfg.DBPath = strings.TrimSpace(cfg.DBPath)
	if cfg.DBPath == "" {
		cfg.DBPath = DefaultDBPath
	}
	cfg.Logging.Level = strings.TrimSpace(cfg.Logging.Level)
	if cfg.Logging.Level == "" {
		cfg.Logging.Level = DefaultLogLevel
	}
	cfg.Logging.Path = strings.TrimSpace(cfg.Logging.Path)
	if cfg.Logging.Path == "" {
		cfg.Logging.Path = DefaultLogPath
	}
	for i := range cfg.Disks {
		cfg.Disks[i].Path = strings.TrimSpace(cfg.Disks[i].Path)
		cfg.Disks[i].Type = strings.TrimSpace(cfg.Disks[i].Type)
		cfg.Disks[i].Label = strings.TrimSpace(cfg.Disks[i].Label)
		cfg.Disks[i].PowerMode = strings.TrimSpace(cfg.Disks[i].PowerMode)
	}
	cfg.Metrics.Token = strings.TrimSpace(cfg.Metrics.Token)
	cfg.SmartReport = NormalizeSmartReport(cfg.SmartReport)
	cfg.Alerts = NormalizeAlertConfig(cfg.Alerts)
	cfg.filePath = path
	if err := cfg.validateAuth(); err != nil {
		logx.Errorf("config: auth validation failed path=%s err=%v", path, err)
		return nil, fmt.Errorf("invalid auth config in %s: %w", path, err)
	}
	logx.Infof(
		"config: loaded path=%s disks=%d interval=%d host=%s port=%d retention=%d log_level=%s log_path=%s",
		path, len(cfg.Disks), cfg.Interval, cfg.Host, cfg.Port, cfg.RetentionCount, cfg.Logging.Level, cfg.Logging.Path,
	)
	return cfg, nil
}

func (c *Config) ValidateAuth() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.validateAuth()
}

func (c *Config) validateAuth() error {
	if strings.TrimSpace(c.Auth.Username) == "" {
		return errors.New("auth.username is empty")
	}
	if strings.TrimSpace(c.Auth.PasswordHash) == "" {
		return errors.New("auth.password_hash is empty; generate one with: htpasswd -bnBC 10 '' <password> | tr -d ':\\n'")
	}
	return nil
}

func (c *Config) Save() error {
	c.saveMu.Lock()
	defer c.saveMu.Unlock()

	c.mu.RLock()
	filePath := c.filePath
	data, err := yaml.Marshal(c)
	c.mu.RUnlock()
	if err != nil {
		logx.Errorf("config: marshal failed path=%s err=%v", filePath, err)
		return err
	}

	logx.Debugf("config: save start path=%s", filePath)
	dir := filepath.Dir(filePath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logx.Errorf("config: create config dir failed dir=%s err=%v", dir, err)
			return fmt.Errorf("create config directory: %w", err)
		}
	}

	tmp, err := os.CreateTemp(dir, ".diskmon-cfg-*.tmp")
	if err != nil {
		if isDirWriteBlocked(err) {
			if _, statErr := os.Stat(filePath); statErr == nil {
				logx.Warnf("config: temp file blocked by dir permissions path=%s err=%v fallback=direct_write", filePath, err)
				if writeErr := writeConfigDirect(filePath, data); writeErr != nil {
					return fmt.Errorf("create temp config file: %w; fallback direct write: %v", err, writeErr)
				}
				logx.Infof("config: save done path=%s bytes=%d mode=direct", filePath, len(data))
				return nil
			}
		}
		logx.Errorf("config: create temp file failed dir=%s err=%v", dir, err)
		return fmt.Errorf("create temp config file: %w", err)
	}
	tmpName := tmp.Name()
	cleanupTmp := func() { _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("write temp config file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("sync temp config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanupTmp()
		return fmt.Errorf("close temp config file: %w", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		cleanupTmp()
		return fmt.Errorf("chmod temp config file: %w", err)
	}
	if err := os.Rename(tmpName, filePath); err != nil {
		if isRenameBlockedByMount(err) {
			logx.Warnf("config: rename blocked by mount path=%s err=%v fallback=direct_write", filePath, err)
			if writeErr := writeConfigDirect(filePath, data); writeErr != nil {
				cleanupTmp()
				return fmt.Errorf("rename temp config file: %w; fallback direct write: %v", err, writeErr)
			}
			cleanupTmp()
			logx.Infof("config: save done path=%s bytes=%d mode=direct", filePath, len(data))
			return nil
		}
		cleanupTmp()
		return fmt.Errorf("rename temp config file: %w", err)
	}
	logx.Infof("config: save done path=%s bytes=%d", filePath, len(data))
	return nil
}

func isDirWriteBlocked(err error) bool {
	return errors.Is(err, syscall.EROFS) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
}

func isRenameBlockedByMount(err error) bool {
	return errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.EPERM)
}

func writeConfigDirect(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open config file: %w", err)
	}
	if err := f.Chmod(0o600); err != nil {
		logx.Warnf("config: chmod before direct write failed path=%s err=%v", path, err)
	}
	if err := f.Truncate(0); err != nil {
		_ = f.Close()
		return fmt.Errorf("truncate config file: %w", err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		_ = f.Close()
		return fmt.Errorf("seek config file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write config file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync config file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close config file: %w", err)
	}
	return nil
}

func (c *Config) Snapshot() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	disks := make([]DiskEntry, len(c.Disks))
	copy(disks, c.Disks)
	proxies := make([]string, len(c.TrustedProxies))
	copy(proxies, c.TrustedProxies)
	return Snapshot{
		Port:           c.Port,
		Host:           c.Host,
		Interval:       c.Interval,
		Disks:          disks,
		Auth:           c.Auth,
		RetentionCount: c.RetentionCount,
		Logging:        c.Logging,
		Notify:         cloneNotify(c.Notify),
		SmartReport:    c.SmartReport,
		Alerts:         c.Alerts,
		Metrics:        c.Metrics,
		TrustedProxies: proxies,
	}
}

func (c *Config) Restore(s Snapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Port = s.Port
	c.Host = s.Host
	c.Interval = s.Interval
	c.Disks = make([]DiskEntry, len(s.Disks))
	copy(c.Disks, s.Disks)
	c.Auth = s.Auth
	c.RetentionCount = s.RetentionCount
	c.Logging = s.Logging
	c.Notify = cloneNotify(s.Notify)
	c.SmartReport = s.SmartReport
	c.Alerts = s.Alerts
	c.Metrics = s.Metrics
	c.TrustedProxies = make([]string, len(s.TrustedProxies))
	copy(c.TrustedProxies, s.TrustedProxies)
}

func cloneNotify(n Notify) Notify {
	if n.Channels == nil {
		return Notify{}
	}
	ch := make([]NotifyChannel, len(n.Channels))
	copy(ch, n.Channels)
	return Notify{Channels: ch}
}

func (c *Config) GetDBPath() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if strings.TrimSpace(c.DBPath) == "" {
		return DefaultDBPath
	}
	return c.DBPath
}

func (c *Config) GetLogLevel() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if strings.TrimSpace(c.Logging.Level) == "" {
		return DefaultLogLevel
	}
	return strings.TrimSpace(c.Logging.Level)
}

func (c *Config) SetLogLevel(level string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Logging.Level = strings.TrimSpace(level)
}

func (c *Config) GetLogPath() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if strings.TrimSpace(c.Logging.Path) == "" {
		return DefaultLogPath
	}
	return strings.TrimSpace(c.Logging.Path)
}

func (c *Config) SetLogPath(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Logging.Path = strings.TrimSpace(path)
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
		return DefaultRetentionCount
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
	return cloneNotify(c.Notify)
}

func (c *Config) SetNotify(n Notify) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Notify = cloneNotify(n)
}

func (c *Config) GetSmartReport() SmartReportConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return NormalizeSmartReport(c.SmartReport)
}

func (c *Config) SetSmartReport(r SmartReportConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.SmartReport = NormalizeSmartReport(r)
}

func (c *Config) GetAlerts() AlertConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return NormalizeAlertConfig(c.Alerts)
}

func (c *Config) SetAlerts(a AlertConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Alerts = NormalizeAlertConfig(a)
}

func (c *Config) GetMetrics() MetricsConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Metrics
}

func (c *Config) SetMetrics(m MetricsConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Metrics = m
}

func (c *Config) GetTrustedProxies() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]string, len(c.TrustedProxies))
	copy(out, c.TrustedProxies)
	return out
}

func (c *Config) SetTrustedProxies(proxies []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.TrustedProxies = make([]string, len(proxies))
	copy(c.TrustedProxies, proxies)
}

func NormalizeSmartReport(r SmartReportConfig) SmartReportConfig {
	mode := strings.ToLower(strings.TrimSpace(r.Mode))
	if mode != SmartReportModeInterval && mode != SmartReportModeCron {
		mode = SmartReportModeInterval
	}
	r.Mode = mode
	if r.Interval <= 0 {
		r.Interval = DefaultReportInterval
	} else if r.Interval < MinReportInterval {
		r.Interval = MinReportInterval
	}
	r.CronExpr = strings.TrimSpace(r.CronExpr)
	if r.CronExpr == "" {
		r.CronExpr = DefaultSmartReportCron
	}
	return r
}
