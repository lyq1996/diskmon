package report

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/notify"
	"github.com/robfig/cron/v3"
)

const (
	defaultReportIntervalSeconds = 86400
	minReportIntervalSeconds     = 300
	ReportStatusIdle             = "idle"
	ReportStatusSent             = "sent"
	ReportStatusFailed           = "failed"
	ReportStatusSkipped          = "skipped"
)

var cronExprParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

type StatusSnapshot struct {
	LastStatus    string    `json:"last_status"`
	LastReason    string    `json:"last_reason,omitempty"`
	LastError     string    `json:"last_error,omitempty"`
	LastAttemptAt time.Time `json:"last_attempt_at,omitempty"`
	LastSentAt    time.Time `json:"last_sent_at,omitempty"`
}

type ConfigReader interface {
	GetSmartReport() config.SmartReportConfig
	GetDiskEntries() []config.DiskEntry
}

type SmartStore interface {
	GetLatestSmartRecord(disk string) (*db.SmartRecord, error)
}

type MessageDispatcher interface {
	DispatchAsync(ctx context.Context, msg notify.Message)
}

type Scheduler struct {
	cfg        ConfigReader
	db         SmartStore
	dispatcher MessageDispatcher

	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	startOnce  sync.Once
	stopOnce   sync.Once
	reconfigCh chan struct{}
	sendNowCh  chan struct{}
	periodicCh chan struct{}

	statusMu sync.RWMutex
	status   StatusSnapshot
}

func NewScheduler(cfg ConfigReader, database SmartStore, dispatcher MessageDispatcher) *Scheduler {
	ctx, cancel := context.WithCancel(context.Background())
	return &Scheduler{
		cfg:        cfg,
		db:         database,
		dispatcher: dispatcher,
		ctx:        ctx,
		cancel:     cancel,
		reconfigCh: make(chan struct{}, 1),
		sendNowCh:  make(chan struct{}, 1),
		periodicCh: make(chan struct{}, 1),
		status: StatusSnapshot{
			LastStatus: ReportStatusIdle,
		},
	}
}

func (s *Scheduler) Start() {
	s.startOnce.Do(func() {
		cfg := normalizeReportConfig(s.cfg.GetSmartReport())
		logx.Infof(
			"report: scheduler start enabled=%v mode=%s interval_sec=%d cron=%q include_healthy=%v send_on_startup=%v",
			cfg.Enabled,
			cfg.Mode,
			cfg.Interval,
			cfg.CronExpr,
			cfg.IncludeHealthy,
			cfg.SendOnStartup,
		)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runLoop()
		}()
	})
}

func (s *Scheduler) Stop() {
	s.stopOnce.Do(func() {
		logx.Infof("report: scheduler stop")
		s.cancel()
		s.wg.Wait()
	})
}

func (s *Scheduler) Reconfigure() {
	select {
	case s.reconfigCh <- struct{}{}:
		logx.Debugf("report: reconfigure requested")
	default:
		logx.Debugf("report: reconfigure ignored queue_full=true")
	}
}

func (s *Scheduler) SendNow() error {
	select {
	case s.sendNowCh <- struct{}{}:
		logx.Infof("report: send-now requested")
		return nil
	default:
		return fmt.Errorf("smart report task already queued")
	}
}

func (s *Scheduler) GetStatus() StatusSnapshot {
	s.statusMu.RLock()
	defer s.statusMu.RUnlock()
	return s.status
}

func (s *Scheduler) runLoop() {
	cfg := normalizeReportConfig(s.cfg.GetSmartReport())
	if cfg.Enabled && cfg.SendOnStartup {
		s.sendReport("startup", cfg)
	}
	runnerStop := s.startRunner(cfg)
	defer runnerStop()

	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.periodicCh:
			current := normalizeReportConfig(s.cfg.GetSmartReport())
			if !current.Enabled {
				s.markSkipped("periodic", "smart report is disabled")
				logx.Debugf("report: periodic send skipped enabled=false")
				continue
			}
			s.sendReport("periodic", current)
		case <-s.sendNowCh:
			current := normalizeReportConfig(s.cfg.GetSmartReport())
			s.sendReport("manual", current)
		case <-s.reconfigCh:
			runnerStop()
			current := normalizeReportConfig(s.cfg.GetSmartReport())
			runnerStop = s.startRunner(current)
			logx.Debugf("report: loop reconfigured mode=%s interval_sec=%d cron=%q", current.Mode, current.Interval, current.CronExpr)
		}
	}
}

func (s *Scheduler) startRunner(cfg config.SmartReportConfig) func() {
	if !cfg.Enabled {
		return func() {}
	}
	if cfg.Mode == config.SmartReportModeCron {
		stop, err := s.startCronRunner(cfg.CronExpr)
		if err == nil {
			return stop
		}
		s.markFailed("schedule", fmt.Sprintf("invalid cron expression: %v", err))
		logx.Warnf("report: start cron runner failed expr=%q err=%v", cfg.CronExpr, err)
		return func() {}
	}
	return s.startIntervalRunner(cfg.Interval)
}

func (s *Scheduler) startIntervalRunner(interval int) func() {
	every := time.Duration(normalizeIntervalSeconds(interval)) * time.Second
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-stopCh:
				return
			case <-ticker.C:
				s.enqueuePeriodic()
			}
		}
	}()
	return func() {
		close(stopCh)
		<-doneCh
	}
}

func (s *Scheduler) startCronRunner(expr string) (func(), error) {
	if _, err := cronExprParser.Parse(expr); err != nil {
		return nil, err
	}
	c := cron.New(cron.WithParser(cronExprParser))
	if _, err := c.AddFunc(expr, func() {
		s.enqueuePeriodic()
	}); err != nil {
		return nil, err
	}
	c.Start()
	return func() {
		ctx := c.Stop()
		if ctx != nil {
			<-ctx.Done()
		}
	}, nil
}

func (s *Scheduler) enqueuePeriodic() {
	select {
	case s.periodicCh <- struct{}{}:
	default:
	}
}

func (s *Scheduler) sendReport(reason string, cfg config.SmartReportConfig) {
	now := time.Now().UTC()
	s.statusMu.Lock()
	s.status.LastAttemptAt = now
	s.status.LastReason = reason
	s.status.LastError = ""
	s.statusMu.Unlock()

	if s.dispatcher == nil {
		s.markFailed(reason, "dispatcher not ready")
		logx.Warnf("report: dispatcher not ready reason=%s", reason)
		return
	}
	msg, err := s.buildMessage(reason, cfg)
	if err != nil {
		s.markFailed(reason, err.Error())
		logx.Warnf("report: build message failed reason=%s err=%v", reason, err)
		return
	}
	s.dispatcher.DispatchAsync(context.Background(), msg)
	s.markSent(reason)
	logx.Infof("report: report dispatched reason=%s status=%s", reason, msg.Status)
}

func (s *Scheduler) markSent(reason string) {
	now := time.Now().UTC()
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.status.LastStatus = ReportStatusSent
	s.status.LastReason = reason
	s.status.LastError = ""
	s.status.LastSentAt = now
	if s.status.LastAttemptAt.IsZero() {
		s.status.LastAttemptAt = now
	}
}

func (s *Scheduler) markFailed(reason, errMsg string) {
	now := time.Now().UTC()
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.status.LastStatus = ReportStatusFailed
	s.status.LastReason = reason
	s.status.LastError = errMsg
	if s.status.LastAttemptAt.IsZero() {
		s.status.LastAttemptAt = now
	}
}

func (s *Scheduler) markSkipped(reason, why string) {
	now := time.Now().UTC()
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.status.LastStatus = ReportStatusSkipped
	s.status.LastReason = reason
	s.status.LastError = why
	s.status.LastAttemptAt = now
}

func (s *Scheduler) buildMessage(reason string, cfg config.SmartReportConfig) (notify.Message, error) {
	now := time.Now().UTC()
	disks := s.cfg.GetDiskEntries()
	if len(disks) == 0 {
		body := fmt.Sprintf(
			"Reason: %s\nGeneratedAt: %s\nSummary: no disks configured.",
			reason,
			now.Format(time.RFC3339),
		)
		return notify.Message{
			Disk:       "all-disks",
			Status:     "REPORT_WARN",
			Title:      "DiskMon SMART Report",
			Body:       body,
			OccurredAt: now,
		}, nil
	}

	type diskSummary struct {
		Path        string
		Status      string
		Temperature string
		Model       string
		CollectedAt string
		Note        string
	}

	summaries := make([]diskSummary, 0, len(disks))
	healthyCount := 0
	failedCount := 0
	unknownCount := 0
	noDataCount := 0
	errorCount := 0

	for _, disk := range disks {
		summary := diskSummary{
			Path:        disk.Path,
			Status:      "NO_DATA",
			CollectedAt: "-",
		}

		rec, err := s.db.GetLatestSmartRecord(disk.Path)
		if err != nil {
			summary.Status = "ERROR"
			summary.Note = "db_read_failed"
			errorCount++
			summaries = append(summaries, summary)
			continue
		}
		if rec == nil {
			noDataCount++
			summaries = append(summaries, summary)
			continue
		}

		summary.CollectedAt = rec.CollectedAt.UTC().Format(time.RFC3339)
		parsed, parseErr := parseSmartRaw(rec.RawJSON)
		if parseErr != nil {
			summary.Status = "UNKNOWN"
			summary.Note = "invalid_json"
			unknownCount++
			summaries = append(summaries, summary)
			continue
		}
		summary.Model = parsed.Model
		summary.Temperature = parsed.Temperature
		summary.Status = parsed.Status
		if parsed.Status == "PASSED" {
			healthyCount++
		} else if parsed.Status == "FAILED" {
			failedCount++
		} else {
			unknownCount++
		}
		summaries = append(summaries, summary)
	}

	status := "REPORT_OK"
	if failedCount > 0 || unknownCount > 0 || noDataCount > 0 || errorCount > 0 {
		status = "REPORT_WARN"
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Reason: %s\n", reason))
	b.WriteString(fmt.Sprintf("GeneratedAt: %s\n", now.Format(time.RFC3339)))
	b.WriteString(fmt.Sprintf(
		"Summary: total=%d healthy=%d failed=%d unknown=%d no_data=%d errors=%d\n",
		len(disks),
		healthyCount,
		failedCount,
		unknownCount,
		noDataCount,
		errorCount,
	))

	included := 0
	for _, item := range summaries {
		if !cfg.IncludeHealthy && item.Status == "PASSED" {
			continue
		}
		included++
		b.WriteString("- ")
		b.WriteString(item.Path)
		b.WriteString(" | ")
		b.WriteString(item.Status)
		if item.Temperature != "" {
			b.WriteString(" | temp=")
			b.WriteString(item.Temperature)
		}
		if item.Model != "" {
			b.WriteString(" | model=")
			b.WriteString(item.Model)
		}
		b.WriteString(" | collected_at=")
		b.WriteString(item.CollectedAt)
		if item.Note != "" {
			b.WriteString(" | note=")
			b.WriteString(item.Note)
		}
		b.WriteString("\n")
	}
	if included == 0 {
		b.WriteString("- No disk details selected for this report.\n")
	}

	return notify.Message{
		Disk:       "all-disks",
		Status:     status,
		Title:      "DiskMon SMART Report",
		Body:       strings.TrimSpace(b.String()),
		OccurredAt: now,
	}, nil
}

type parsedSmart struct {
	Status      string
	Temperature string
	Model       string
}

func parseSmartRaw(raw string) (*parsedSmart, error) {
	var data map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return nil, err
	}
	out := &parsedSmart{Status: "UNKNOWN"}
	if model, ok := data["model_name"].(string); ok {
		out.Model = trimText(model, 64)
	}
	if tempObj, ok := data["temperature"].(map[string]interface{}); ok {
		if current, ok := asFloat(tempObj["current"]); ok {
			out.Temperature = fmt.Sprintf("%.0fC", current)
		}
	}
	if statusObj, ok := data["smart_status"].(map[string]interface{}); ok {
		if passed, ok := statusObj["passed"].(bool); ok {
			if passed {
				out.Status = "PASSED"
			} else {
				out.Status = "FAILED"
			}
		}
	}
	return out, nil
}

func asFloat(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func trimText(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return s[:max-3] + "..."
}

func normalizeIntervalSeconds(interval int) int {
	if interval < minReportIntervalSeconds {
		return defaultReportIntervalSeconds
	}
	return interval
}

func normalizeReportConfig(cfg config.SmartReportConfig) config.SmartReportConfig {
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode == "" {
		cfg.Mode = config.SmartReportModeInterval
	}
	if cfg.Mode != config.SmartReportModeInterval && cfg.Mode != config.SmartReportModeCron {
		cfg.Mode = config.SmartReportModeInterval
	}
	cfg.CronExpr = strings.TrimSpace(cfg.CronExpr)
	if cfg.CronExpr == "" {
		cfg.CronExpr = config.DefaultSmartReportCron
	}
	if cfg.Interval <= 0 {
		cfg.Interval = defaultReportIntervalSeconds
	}
	return cfg
}
