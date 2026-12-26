package service

import (
	"strings"
	"sync"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/report"
	"github.com/lyq1996/diskmon/internal/smart"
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

type extendedConfigStore interface {
	GetLogLevel() string
	SetLogLevel(string)
	GetAlerts() config.AlertConfig
	SetAlerts(config.AlertConfig)
	GetMetrics() config.MetricsConfig
	SetMetrics(config.MetricsConfig)
	GetTrustedProxies() []string
	SetTrustedProxies([]string)
}

type rollbackConfigStore interface {
	Snapshot() config.Snapshot
	Restore(config.Snapshot)
}

type SmartStore interface {
	GetLatestSmartRecord(disk string) (*db.SmartRecord, error)
	GetSmartRecords(disk string, limit int) ([]*db.SmartRecord, error)
	GetSmartRecordsMeta(disk string, limit int) ([]*db.SmartRecordMeta, error)
	GetSmartRecordByID(id int64) (*db.SmartRecord, error)
	Ping() error
}

type batchSmartStore interface {
	GetLatestSmartRecords(disks []string) (map[string]*db.SmartRecord, error)
}

type recentSmartStore interface {
	GetRecentSmartRecordsByDisk(disks []string, perDisk int) (map[string][]*db.SmartRecord, error)
}

type alertHistoryStore interface {
	GetAlertEvents(disk string, limit int) ([]*db.AlertEvent, error)
}

type Collector interface {
	Reconfigure()
	CollectDiskAsync(entry config.DiskEntry)
	CollectNow()
}

type collectorStatusReader interface {
	Status() smart.CollectorStatus
}

type diskRuntimeStateReader interface {
	GetDiskStates() map[string]smart.DiskRuntimeState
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

type ServiceError struct {
	Code       string
	Message    string
	HTTPStatus int
}

func (e *ServiceError) Error() string { return e.Message }

type Service struct {
	cfg            ConfigStore
	db             SmartStore
	collector      Collector
	reporter       Reporter
	scanner        *smart.Scanner
	selfTester     smart.SelfTestRunner
	settingsMu     sync.Mutex
	runtimeLogPath string
}

func New(cfg ConfigStore, database SmartStore, collector Collector, reporters ...Reporter) *Service {
	reporter := Reporter(noopReporter{})
	if len(reporters) > 0 && reporters[0] != nil {
		reporter = reporters[0]
	}
	activeLog := strings.TrimSpace(logx.ActiveLogPath())
	if activeLog == "" && cfg != nil {
		activeLog = strings.TrimSpace(cfg.GetLogPath())
	}
	return &Service{
		cfg:            cfg,
		db:             database,
		collector:      collector,
		reporter:       reporter,
		scanner:        smart.NewScanner(nil, nil),
		selfTester:     smart.ExecSelfTestRunner{},
		runtimeLogPath: activeLog,
	}
}

func (s *Service) SetScanner(scanner *smart.Scanner) {
	if scanner != nil {
		s.scanner = scanner
	}
}

func (s *Service) SetSelfTestRunner(runner smart.SelfTestRunner) {
	if runner != nil {
		s.selfTester = runner
	}
}

func (s *Service) CollectNow() { s.collector.CollectNow() }

func (s *Service) Ping() error { return s.db.Ping() }

func (s *Service) GetTrustedProxies() []string {
	if ext, ok := s.cfg.(extendedConfigStore); ok {
		return ext.GetTrustedProxies()
	}
	return nil
}

func (s *Service) GetMetricsConfig() config.MetricsConfig {
	if ext, ok := s.cfg.(extendedConfigStore); ok {
		return ext.GetMetrics()
	}
	return config.MetricsConfig{Enabled: true}
}
